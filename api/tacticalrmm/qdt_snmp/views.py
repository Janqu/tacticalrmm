import asyncio
import datetime as dt
import ipaddress
import json
import logging
import re
from pathlib import Path

from django.conf import settings
from django.core.cache import cache
from django.db import transaction
from django.shortcuts import get_object_or_404
from django.utils import timezone as djangotime
from rest_framework.exceptions import PermissionDenied
from rest_framework.permissions import IsAuthenticated
from rest_framework.response import Response
from rest_framework.views import APIView

from accounts.models import APIKey
from agents.models import Agent
from clients.models import Site
from core.serializers import mask_token
from logs.models import AuditLog
from tacticalrmm.auth import APIAuthentication
from tacticalrmm.helpers import notify_error
from tacticalrmm.permissions import _has_perm, _has_perm_on_agent, _has_perm_on_site

from .alerting import evaluate
from .models import SnmpAlert, SnmpDevice, SnmpDevicePreset, SnmpReading
from .presets import builtin_presets_for
from .provisioning import (
    NoProbeAgentError,
    ensure_probe_for_site,
    ensure_device_probe,
    pick_probe_agent,
    probe_status,
    probe_task_exists,
)
from .serializers import (
    SnmpDeviceSerializer,
    SnmpDevicePresetSerializer,
    ProbeConnectionSerializer,
    ProbeAgentSerializer,
    SnmpIngestSerializer,
    SnmpProbeDeviceSerializer,
    SnmpReadingSerializer,
)

logger = logging.getLogger("trmm")

# devices are site infrastructure, so they ride on the site permissions rather than
# adding a Role field, which would mean a migration on the upstream accounts app
READ_PERM = "can_list_sites"
WRITE_PERM = "can_manage_sites"

MAX_READING_DAYS = 365

# shipped to the probe agent for discovery, so the "Erkennen" button always runs the
# same code as the scheduled poll rather than a copy that can drift
PROBE_SCRIPT = Path(__file__).resolve().parent / "probe" / "snmp_probe.py"
DISCOVER_TIMEOUT = 120

# the ip argument ends up in the probe's argv, so it must be provably a host:
# anything else (option injection, template syntax) is rejected at the door
_HOSTNAME_RE = re.compile(
    r"^(?=.{1,253}\.?$)[a-zA-Z0-9_]([a-zA-Z0-9_-]{0,61}[a-zA-Z0-9_])?"
    r"(\.[a-zA-Z0-9_]([a-zA-Z0-9_-]{0,61}[a-zA-Z0-9_])?)*\.?$"
)


def _is_valid_host(value: str) -> bool:
    try:
        ipaddress.ip_address(value)
        return True
    except ValueError:
        return bool(_HOSTNAME_RE.match(value))


def _require(request, perm: str) -> None:
    if not _has_perm(request, perm):
        raise PermissionDenied()


def _require_site(request, site_id: int) -> None:
    if not _has_perm_on_site(request.user, site_id):
        raise PermissionDenied()


def _check_device_probe(request, serializer):
    previous = getattr(serializer.instance, "probe_agent", None)
    if serializer.validated_data.get("probe_agent", previous) != previous:
        _require(request, "can_run_scripts")
        agent = serializer.validated_data["probe_agent"]
        if agent and not _has_perm_on_agent(request.user, agent.agent_id):
            raise PermissionDenied()


def _device_response(request, device):
    data = SnmpDeviceSerializer(device).data
    if device.probe_agent_id or not probe_task_exists(device.site):
        if not _has_perm(request, "can_run_scripts"):
            data["probe_warning"] = "Poller setup requires can_run_scripts permission."
        else:
            try:
                chosen = device.probe_agent or pick_probe_agent(device.site_id) or pick_probe_agent(device.site_id, ignore_configured=True)
                if chosen and not _has_perm_on_agent(request.user, chosen.agent_id):
                    data["probe_warning"] = "No permission to run this poller agent."
                    return Response(data)
                ensure_device_probe(device, request.build_absolute_uri("/"))
            except NoProbeAgentError as err:
                data["probe_warning"] = str(err)
            except Exception:
                logger.exception("Device poller setup failed")
                data["probe_warning"] = "Poller setup failed; check the selected agent."
    return Response(data)


class GetAddSnmpDevices(APIView):
    permission_classes = [IsAuthenticated]

    def get(self, request):
        _require(request, READ_PERM)

        devices = (
            SnmpDevice.objects.select_related("site__client")
            .filter_by_role(request.user)  # type: ignore
            .order_by("site__client__name", "site__name", "name")
        )

        if "site" in request.query_params:
            devices = devices.filter(site_id=request.query_params["site"])
        elif "client" in request.query_params:
            devices = devices.filter(site__client_id=request.query_params["client"])

        return Response(SnmpDeviceSerializer(devices, many=True).data)

    def post(self, request):
        _require(request, WRITE_PERM)

        serializer = SnmpDeviceSerializer(data=request.data)
        serializer.is_valid(raise_exception=True)
        _require_site(request, serializer.validated_data["site"].pk)
        _check_device_probe(request, serializer)
        return _device_response(request, serializer.save())


class GetUpdateDeleteSnmpDevice(APIView):
    permission_classes = [IsAuthenticated]

    def _get(self, request, pk: int, perm: str) -> SnmpDevice:
        _require(request, perm)
        device = get_object_or_404(SnmpDevice.objects.select_related("site"), pk=pk)
        _require_site(request, device.site_id)
        return device

    def get(self, request, pk):
        return Response(
            SnmpDeviceSerializer(self._get(request, pk, READ_PERM)).data
        )

    def put(self, request, pk):
        device = self._get(request, pk, WRITE_PERM)
        serializer = SnmpDeviceSerializer(instance=device, data=request.data, partial=True)
        serializer.is_valid(raise_exception=True)

        # moving a device to a site the caller cannot see would be a way out of scope
        if "site" in serializer.validated_data:
            _require_site(request, serializer.validated_data["site"].pk)

        _check_device_probe(request, serializer)
        return _device_response(request, serializer.save())

    def delete(self, request, pk):
        self._get(request, pk, WRITE_PERM).delete()
        return Response("Device was removed")


class GetAddSnmpDevicePresets(APIView):
    """Reusable metric_map/thresholds combos, saved from a device that was
    already discovered - so the next QNAP or firewall of the same model does
    not need Discovery run against it too."""

    permission_classes = [IsAuthenticated]

    def get(self, request):
        _require(request, READ_PERM)
        device_type = request.query_params.get("device_type")
        presets = SnmpDevicePreset.objects.all()
        if device_type:
            presets = presets.filter(device_type=device_type)
        return Response(
            builtin_presets_for(device_type)
            + SnmpDevicePresetSerializer(presets, many=True).data
        )

    def post(self, request):
        _require(request, WRITE_PERM)
        _require(request, "can_edit_core_settings")
        serializer = SnmpDevicePresetSerializer(data=request.data)
        serializer.is_valid(raise_exception=True)
        serializer.save()
        return Response(serializer.data, status=201)


class DeleteSnmpDevicePreset(APIView):
    permission_classes = [IsAuthenticated]

    def delete(self, request, pk):
        _require(request, WRITE_PERM)
        _require(request, "can_edit_core_settings")
        get_object_or_404(SnmpDevicePreset, pk=pk).delete()
        return Response("Preset was removed")


class DiscoverSnmpDevice(APIView):
    """The "Erkennen" button in the device form. Walks the device from an online
    agent at its site — the same thing the discover_snmp_device MCP tool does — and
    returns what the device actually exposes, including a suggested metric_map."""

    permission_classes = [IsAuthenticated]

    def post(self, request):
        # this runs code on an agent, so site management alone is not enough -
        # same bar as the upstream runscript endpoints
        _require(request, WRITE_PERM)
        _require(request, "can_run_scripts")

        connection = ProbeConnectionSerializer(data=request.data)
        connection.is_valid(raise_exception=True)
        site_id = connection.validated_data["site"]
        ip = str(request.data.get("ip") or "").strip()
        if not site_id or not ip:
            return notify_error("site and ip are required")
        if not _is_valid_host(ip):
            return notify_error("ip must be an ip address or a hostname")
        _require_site(request, site_id)

        port = connection.validated_data["port"]

        community = connection.validated_data["community"]
        if community.startswith("-"):
            # argparse would read this as a flag, not as the community value
            return notify_error("community must not start with a dash")
        if "•" in community and request.data.get("device"):
            # the edit form shows the community masked; an unchanged value means
            # "the stored one", which only the server still has
            device = get_object_or_404(
                SnmpDevice, pk=request.data["device"], site_id=site_id
            )
            community = device.community

        probe_id = connection.validated_data.get("probe_agent")
        agent = get_object_or_404(Agent, pk=probe_id, site_id=site_id) if probe_id else pick_probe_agent(site_id)
        if agent is None:
            return notify_error("no online agent at this site to probe from")
        # can_run_scripts is global, so the agent itself still needs a scope check
        if not _has_perm_on_agent(request.user, agent.agent_id):
            raise PermissionDenied()

        result = _run_probe(
            request,
            agent,
            ["--dump", ip, "--community", community, "--port", str(port)],
            secret=community,
        )
        if isinstance(result, Response):
            return result
        return Response(result)


def _redact_probe_result(value, secret):
    if isinstance(value, str):
        return value.replace(secret, "[redacted]")
    if isinstance(value, list):
        return [_redact_probe_result(item, secret) for item in value]
    if isinstance(value, dict):
        return {key: _redact_probe_result(item, secret) for key, item in value.items()}
    return value


def _run_probe(request, agent, script_args: list, secret: str = ""):
    """Ship the probe script to an agent and parse what it prints.

    Returns the parsed json on success, or an error Response. `secret` is masked
    in the audit record - the community never lands in the log in the clear.
    """
    data = {
        "func": "runscriptfull",
        "timeout": DISCOVER_TIMEOUT,
        "script_args": script_args,
        "payload": {"code": PROBE_SCRIPT.read_text(), "shell": "python"},
        "run_as_user": False,
        "env_vars": [],
        "nushell_enable_config": settings.NUSHELL_ENABLE_CONFIG,
        "deno_default_permissions": settings.DENO_DEFAULT_PERMISSIONS,
    }

    # one in-flight probe run per user: each can hold a web worker for up to two
    # minutes, so repeated clicks must not pile up into worker exhaustion
    lock_key = f"qdt-snmp-probe-lock-{request.user.pk}"
    if not cache.add(lock_key, 1, timeout=DISCOVER_TIMEOUT + 10):
        return notify_error("another probe run is still in flight, wait for it")
    try:
        r = asyncio.run(agent.nats_cmd(data, timeout=DISCOVER_TIMEOUT + 5, wait=True))
    finally:
        cache.delete(lock_key)

    if secret:
        r = _redact_probe_result(r, secret)
    audited = dict(data)
    if secret:
        audited["script_args"] = [
            mask_token(a) if a == secret else a for a in script_args
        ]
    AuditLog.audit_test_script_run(
        username=request.user.username,
        agent=agent,
        before_value=audited,
        after_value=r,
        debug_info={"ip": request._client_ip},
    )

    if r == "timeout":
        return notify_error(f"the probe agent {agent.hostname} did not answer in time")
    if r == "natsdown":
        return notify_error("the agent cannot be reached right now")
    if not isinstance(r, dict):
        return notify_error("unexpected answer from the probe agent")
    if r.get("retcode"):
        detail = (r.get("stderr") or r.get("stdout") or "unknown error").strip()
        return notify_error(f"the probe failed on {agent.hostname}: {detail}")
    try:
        return json.loads(r.get("stdout") or "")
    except ValueError:
        return notify_error("the probe did not return json")


class ScanSnmpSubnet(APIView):
    """Probe a whole subnet from the site's probe agent and list what answers.

    Same permission bar as DiscoverSnmpDevice: this sends packets to up to a
    thousand hosts, so it is gated like running code on the agent.
    """

    permission_classes = [IsAuthenticated]

    MAX_HOSTS = 1024

    def post(self, request):
        _require(request, WRITE_PERM)
        _require(request, "can_run_scripts")

        connection = ProbeConnectionSerializer(data=request.data)
        connection.is_valid(raise_exception=True)
        site_id = connection.validated_data["site"]
        cidr = str(request.data.get("cidr") or "").strip()
        if not site_id or not cidr:
            return notify_error("site and cidr are required")
        _require_site(request, site_id)

        try:
            network = ipaddress.ip_network(cidr, strict=False)
        except ValueError:
            return notify_error("cidr is not a valid subnet")
        if network.version != 4:
            return notify_error("subnet scans currently support IPv4 only")
        if network.num_addresses > self.MAX_HOSTS:
            return notify_error("subnet too large, /22 is the maximum")

        port = connection.validated_data["port"]
        community = connection.validated_data["community"]
        if community.startswith("-"):
            # argparse would read this as a flag, not as the community value
            return notify_error("community must not start with a dash")

        agent = pick_probe_agent(site_id)
        if agent is None:
            return notify_error("no online agent at this site to probe from")
        if not _has_perm_on_agent(request.user, agent.agent_id):
            raise PermissionDenied()

        result = _run_probe(
            request,
            agent,
            ["--scan", cidr, "--community", community, "--port", str(port)],
            secret=community,
        )
        if isinstance(result, Response):
            return result
        return Response(result)


class SiteProbe(APIView):
    """Status and self-service setup of the site's poller.

    POST runs the provisioning again on demand - it refreshes the script body,
    repairs a broken task and re-homes a poller whose agent went away.
    """

    permission_classes = [IsAuthenticated]

    def _site(self, request, site_id: int, perm: str) -> Site:
        _require(request, perm)
        _require_site(request, site_id)
        return get_object_or_404(Site, pk=site_id)

    def get(self, request, site_id):
        site = self._site(request, site_id, READ_PERM)
        return Response(probe_status(site))

    def post(self, request, site_id):
        site = self._site(request, site_id, WRITE_PERM)
        # provisioning schedules code execution on an agent
        _require(request, "can_run_scripts")
        options = ProbeAgentSerializer(data=request.data)
        options.is_valid(raise_exception=True)
        agent_id = options.validated_data.get("agent_id")
        agent = (get_object_or_404(Agent, pk=agent_id, site=site) if agent_id else
                 pick_probe_agent(site_id) or pick_probe_agent(site_id, ignore_configured=True))
        if agent and not _has_perm_on_agent(request.user, agent.agent_id):
            raise PermissionDenied()
        try:
            ensure_probe_for_site(
                site=site,
                api_url=request.build_absolute_uri("/"),
                agent=agent,
            )
        except NoProbeAgentError as err:
            return notify_error(str(err))
        return Response(probe_status(site))


class DeviceProbe(APIView):
    permission_classes = [IsAuthenticated]

    def get(self, request, pk):
        device = GetUpdateDeleteSnmpDevice()._get(request, pk, READ_PERM)
        return Response(probe_status(device.site, device))

    def post(self, request, pk):
        device = GetUpdateDeleteSnmpDevice()._get(request, pk, WRITE_PERM)
        _require(request, "can_run_scripts")
        agent = device.probe_agent or pick_probe_agent(device.site_id) or pick_probe_agent(device.site_id, ignore_configured=True)
        if agent and not _has_perm_on_agent(request.user, agent.agent_id):
            raise PermissionDenied()
        try:
            ensure_device_probe(device, request.build_absolute_uri("/"))
        except NoProbeAgentError as err:
            return notify_error(str(err))
        return Response(probe_status(device.site, device))


class SnmpDeviceReadings(APIView):
    permission_classes = [IsAuthenticated]

    def get(self, request, pk):
        _require(request, READ_PERM)
        device = get_object_or_404(SnmpDevice, pk=pk)
        _require_site(request, device.site_id)

        try:
            days = int(request.query_params.get("days", 30))
            if not 1 <= days <= MAX_READING_DAYS:
                return notify_error(f"days must be between 1 and {MAX_READING_DAYS}")
        except ValueError:
            return notify_error("days must be an integer")

        readings = device.readings.filter(
            timestamp__gte=djangotime.now() - dt.timedelta(days=days)
        )
        if "metric" in request.query_params:
            readings = readings.filter(metric=request.query_params["metric"])

        return Response(SnmpReadingSerializer(readings, many=True).data)


class SnmpLatestReadings(APIView):
    """Newest sample per device and metric, for the fleet overview. One query for
    the whole list page instead of one round trip per device."""

    permission_classes = [IsAuthenticated]

    def get(self, request):
        _require(request, READ_PERM)
        devices = SnmpDevice.objects.filter_by_role(request.user)  # type: ignore
        if "site" in request.query_params:
            devices = devices.filter(site_id=request.query_params["site"])
        elif "client" in request.query_params:
            devices = devices.filter(site__client_id=request.query_params["client"])

        latest = (
            SnmpReading.objects.filter(device__in=devices)
            # device_id, not device: ordering by the FK would order by the related
            # model's meta ordering and break the distinct-on match
            .order_by("device_id", "metric", "-timestamp")
            .distinct("device_id", "metric")
        )

        out: dict = {}
        for reading in latest:
            out.setdefault(reading.device_id, {})[reading.metric] = {
                "value": reading.value,
                "timestamp": reading.timestamp,
            }
        return Response(out)


class SnmpOpenAlerts(APIView):
    """Open threshold alerts across the fleet, for badges in the device list."""

    permission_classes = [IsAuthenticated]

    def get(self, request):
        _require(request, READ_PERM)
        devices = SnmpDevice.objects.filter_by_role(request.user)  # type: ignore

        alerts = SnmpAlert.objects.filter(device__in=devices).select_related(
            "device__site__client"
        )
        return Response(
            [
                {
                    "device": a.device_id,
                    "device_name": a.device.name,
                    "client_name": a.device.site.client.name,
                    "site_name": a.device.site.name,
                    "metric": a.metric,
                    "severity": a.severity,
                    "created_time": a.created_time,
                }
                for a in alerts
            ]
        )


class SnmpDeviceCounters(APIView):
    """Printed pages per calendar month, from the pages.total counter readings.

    The counter only ever climbs, so a month's volume is last-reading minus the
    previous month's last reading. A drop means the counter was reset (firmware
    update, exchanged unit) - that month gets no number instead of a negative one.
    """

    permission_classes = [IsAuthenticated]

    MAX_MONTHS = 36

    def get(self, request, pk):
        _require(request, READ_PERM)
        device = get_object_or_404(SnmpDevice, pk=pk)
        _require_site(request, device.site_id)

        try:
            months = int(request.query_params.get("months", 12))
            if not 1 <= months <= self.MAX_MONTHS:
                return notify_error(f"months must be between 1 and {self.MAX_MONTHS}")
        except ValueError:
            return notify_error("months must be an integer")

        # last reading per month over the whole series, so the first month in the
        # window still gets its delta against the month before it
        last_of_month: dict = {}
        resets = set()
        previous_value = None
        for ts, value in (
            device.readings.filter(metric="pages.total", value__isnull=False)
            .order_by("timestamp")
            .values_list("timestamp", "value")
        ):
            key = (ts.year, ts.month)
            if previous_value is not None and value < previous_value:
                resets.add(key)
            last_of_month[key] = value
            previous_value = value

        out = []
        previous = None
        previous_month = None
        for year, month in sorted(last_of_month):
            counter = last_of_month[(year, month)]
            reset = (year, month) in resets
            month_number = year * 12 + month
            gap = previous_month is not None and month_number != previous_month + 1
            out.append(
                {
                    "month": f"{year}-{month:02d}",
                    "counter": counter,
                    "pages": (
                        None
                        if previous is None or reset or gap
                        else round(counter - previous)
                    ),
                    "reset": reset,
                }
            )
            previous = counter
            previous_month = month_number

        return Response(out[-months:])


class ProbeDevices(APIView):
    """What the polling script on the probe agent asks for. Scoped to that agent's
    site, so a probe can never see or write devices at another customer."""

    authentication_classes = [APIAuthentication]
    permission_classes = [IsAuthenticated]

    def _site_id(self, request, agent_id: str) -> int:
        _require(request, READ_PERM)
        agent = get_object_or_404(Agent, agent_id=agent_id)
        identity = f"snmp-probe-{agent.site_id}"
        # Polling credentials are a separate trust boundary from dashboard access.
        if (request.user.username != identity or not isinstance(request.auth, str)
                or not APIKey.objects.filter(
                    name=identity, key=request.auth, user=request.user).exists()):
            raise PermissionDenied("A dedicated API key for this site's probe is required.")
        if not _has_perm_on_agent(request.user, agent_id):
            raise PermissionDenied()
        return agent.site_id

    def _devices(self, agent_id, site_id):
        from django.db.models import Q
        from autotasks.models import AutomatedTask
        agent = get_object_or_404(Agent, agent_id=agent_id, site_id=site_id)
        default = AutomatedTask.objects.filter(name="QDT SNMP Poller", agent__site_id=site_id).first()
        scope = Q(probe_agent=agent)
        if default and default.agent_id == agent.pk:
            scope |= Q(probe_agent__isnull=True)
        return SnmpDevice.objects.filter(scope, site_id=site_id, enabled=True)

    def get(self, request, agent_id):
        devices = self._devices(agent_id, self._site_id(request, agent_id))
        return Response(SnmpProbeDeviceSerializer(devices, many=True).data)

    def post(self, request, agent_id):
        site_id = self._site_id(request, agent_id)

        serializer = SnmpIngestSerializer(data=request.data, many=True, max_length=1000)
        serializer.is_valid(raise_exception=True)

        ids = [r["id"] for r in serializer.validated_data]
        if len(ids) != len(set(ids)):
            return notify_error("duplicate device ids in poll")
        by_id = {
            d.pk: d for d in self._devices(agent_id, site_id)
        }
        unknown = [r["id"] for r in serializer.validated_data if r["id"] not in by_id]
        if unknown:
            return notify_error(f"unknown or disabled device ids for this site: {unknown}")

        now = djangotime.now()
        readings, raised = [], []

        with transaction.atomic():
            by_id = {d.pk: d for d in self._devices(agent_id, site_id).select_for_update().filter(
                pk__in=by_id
            ).order_by("pk")}
            if any(r["id"] not in by_id for r in serializer.validated_data):
                return notify_error("device scope changed; retry the poll")
            for result in serializer.validated_data:
                device = by_id[result["id"]]

                if result["reachable"]:
                    if device.device_type == "switch" and "switch_snapshot" in result:
                        device.switch_snapshot = {**result["switch_snapshot"], "collected_at": now.isoformat()}
                    device.last_seen = now
                    device.last_error = None
                    for field in ("model_name", "serial"):
                        if result.get(field):
                            setattr(device, field, result[field])
                else:
                    device.last_error = result.get("error") or "unreachable"

                device.save(
                    update_fields=["last_seen", "last_error", "model_name", "serial", "switch_snapshot"]
                )

                metrics = result.get("metrics") or {} if result["reachable"] else {}
                readings += [
                    SnmpReading(device=device, metric=metric, value=value)
                    for metric, value in metrics.items()
                ]
                raised += evaluate(device, metrics, result["reachable"])

            SnmpReading.objects.bulk_create(readings)

        return Response({
            "devices": len(serializer.validated_data),
            "readings": len(readings),
            "alerts": raised,
        })
