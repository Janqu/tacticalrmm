import datetime as dt
from django.db.models import Count

from django.shortcuts import get_object_or_404
from django.utils import timezone as djangotime
from rest_framework.permissions import IsAuthenticated
from rest_framework.exceptions import PermissionDenied
from rest_framework import generics
from rest_framework.response import Response
from rest_framework.views import APIView

from agents.models import Agent
from alerts.models import Alert
from clients.models import Client
from tacticalrmm.constants import AgentMonType
from tacticalrmm.permissions import _has_perm

from .topics import build_topic
from .models import ReportConfiguration
from .permissions import ReportPermission, visible_sites
from .serializers import ReportOptionsSerializer, ReportConfigurationSerializer

PATCH_LOOKBACK_DAYS = 30


def _agent_patch_summary(agent: Agent, since=None) -> dict:
    updates = agent.winupdates.all()
    since = since or djangotime.now() - dt.timedelta(days=PATCH_LOOKBACK_DAYS)
    return {
        "installed": updates.filter(installed=True).count(),
        "installed_recently": updates.filter(
            installed=True, date_installed__gte=since
        ).count(),
        "pending": updates.filter(installed=False, action="approve").count(),
        "missing": updates.filter(
            installed=False, action__in=["nothing", "inherit"]
        ).count(),
    }


def _agent_check_summary(agent: Agent) -> dict:
    checks = agent.get_checks_with_policies(exclude_overridden=True)
    summary = {"passing": 0, "failing": 0, "pending": 0}
    for check in checks:
        result = getattr(check, "check_result", None)
        status = result.status if result else "pending"
        summary[status] = summary.get(status, 0) + 1
    return summary


def build_health_report(request, client_id, filters):
    client = get_object_or_404(Client, pk=client_id)

    sites = visible_sites(request.user).filter(client=client)
    if not sites.exists():
        # Unrestricted users can also report on an empty client.
        role = request.user.get_and_set_role_cache()
        unrestricted = request.user.is_superuser or (
            role
            and (
                role.is_superuser
                or (
                    not role.can_view_clients.exists()
                    and not role.can_view_sites.exists()
                )
                or role.can_view_clients.filter(pk=client.pk).exists()
            )
        )
        if not unrestricted:
            raise PermissionDenied()
    if filters.get("site_id"):
        get_object_or_404(sites, pk=filters["site_id"])
        sites = sites.filter(pk=filters["site_id"])
    generated_at = djangotime.now()
    since = generated_at - dt.timedelta(days=filters["patch_days"])
    if filters.get("template") == "printers":
        from .printers import build_printer_report
        return build_printer_report(client, sites, filters, generated_at, since)
    agents = (
        Agent.objects.filter(site__in=sites)
        .select_related("site")
        .order_by("hostname", "pk")
    )
    if filters["monitoring_type"] != "all":
        agents = agents.filter(monitoring_type=filters["monitoring_type"])
    if filters.get("template") == "software":
        agents = agents.prefetch_related("installedsoftware_set")
    open_alerts = Alert.objects.filter(agent__in=agents, resolved=False)
    alert_counts = dict(
        open_alerts.values("agent_id")
        .annotate(total=Count("pk"))
        .values_list("agent_id", "total")
    )
    alert_total = sum(alert_counts.values())

    agent_rows = []
    totals = {
        "online": 0,
        "offline": 0,
        "overdue": 0,
        "patches_pending": 0,
        "patches_installed_recently": 0,
        "checks_failing": 0,
    }

    for agent in agents:
        status = agent.status
        totals[status] = totals.get(status, 0) + 1

        patches = _agent_patch_summary(agent, since)
        checks = _agent_check_summary(agent)
        totals["patches_pending"] += patches["pending"]
        totals["patches_installed_recently"] += patches["installed_recently"]
        totals["checks_failing"] += checks["failing"]

        agent_rows.append(
            {
                "agent_id": agent.agent_id,
                "site_id": agent.site_id,
                "hostname": agent.hostname,
                "site": agent.site.name,
                "status": status,
                "monitoring_type": agent.monitoring_type,
                "operating_system": agent.operating_system,
                "last_seen": agent.last_seen,
                "needs_reboot": agent.needs_reboot,
                "patches": patches,
                "checks": checks,
                "open_alerts": alert_counts.get(agent.pk, 0),
            }
        )

    alert_rows = [
        {
            "id": alert.pk,
            "agent_id": alert.agent.agent_id,
            "hostname": alert.agent.hostname,
            "severity": alert.severity,
            "message": alert.message,
            "alert_time": alert.alert_time,
        }
        for alert in open_alerts.select_related("agent").order_by("-alert_time", "pk")[
            :500
        ]
    ]

    report = {
        "client": {"id": client.pk, "name": client.name},
        "generated_at": generated_at,
        "site_scope": list(sites.order_by("pk").values("id", "name")),
        "patch_since": since,
        "filters": filters,
        "alerts_truncated": alert_total > 500,
        "patch_lookback_days": filters["patch_days"],
        "summary": {
            "total_agents": len(agent_rows),
            "servers": sum(
                1 for a in agents if a.monitoring_type == AgentMonType.SERVER
            ),
            "workstations": sum(
                1 for a in agents if a.monitoring_type == AgentMonType.WORKSTATION
            ),
            "online": totals["online"],
            "offline": totals["offline"],
            "overdue": totals["overdue"],
            "patches_pending": totals["patches_pending"],
            "patches_installed_recently": totals["patches_installed_recently"],
            "checks_failing": totals["checks_failing"],
            "open_alerts": alert_total,
            "patches_missing": sum(a["patches"]["missing"] for a in agent_rows),
            "needs_reboot": sum(bool(a["needs_reboot"]) for a in agent_rows),
        },
        "agents": agent_rows,
        "alerts": alert_rows,
    }

    topic = build_topic(filters, agents)
    if topic is not None:
        report["topic"] = topic
        report["summary"].update({m["key"]: m["value"] for m in topic["metrics"]})
    return report


class ClientHealthReportView(APIView):
    permission_classes = [IsAuthenticated, ReportPermission]

    def get(self, request, client_id: int):
        options = ReportOptionsSerializer(data=request.query_params)
        options.is_valid(raise_exception=True)
        return Response(build_health_report(request, client_id, options.validated_data))


class ReportOptionsView(APIView):
    permission_classes = [IsAuthenticated, ReportPermission]

    def get(self, request):
        sites = (
            visible_sites(request.user)
            .select_related("client")
            .order_by("client__name", "name")
        )
        clients = {}
        for site in sites:
            clients.setdefault(
                site.client_id,
                {"id": site.client_id, "name": site.client.name, "sites": []},
            )
            clients[site.client_id]["sites"].append({"id": site.pk, "name": site.name})
        return Response(
            {
                "clients": list(clients.values()),
                "can_manage": _has_perm(request, "can_manage_reports"),
            }
        )


class ConfigurationListView(generics.ListCreateAPIView):
    permission_classes = [IsAuthenticated, ReportPermission]
    serializer_class = ReportConfigurationSerializer

    def get_queryset(self):
        return ReportConfiguration.objects.filter(owner=self.request.user)

    def perform_create(self, serializer):
        serializer.save(owner=self.request.user)


class ConfigurationDetailView(generics.RetrieveUpdateDestroyAPIView):
    permission_classes = [IsAuthenticated, ReportPermission]
    serializer_class = ReportConfigurationSerializer

    def get_queryset(self):
        return ReportConfiguration.objects.filter(owner=self.request.user)
