import base64
import csv
import io
import json

import requests
from django.core.cache import cache
from django.db import IntegrityError, transaction
from django.db.models import Q
from django.http import HttpResponse
from PIL import Image, UnidentifiedImageError
from django.shortcuts import get_object_or_404
from rest_framework import generics
from rest_framework.exceptions import APIException, ValidationError
from rest_framework.pagination import PageNumberPagination
from rest_framework.permissions import BasePermission
from rest_framework.response import Response
from rest_framework.views import APIView

from agents.models import Agent
from core.utils import get_core_settings
from qdt_reports.permissions import visible_sites
from qdt_snmp.models import SnmpDevice
from tacticalrmm.permissions import _has_perm

from .models import Asset, AssetEvent, DeviceProfile, CATEGORIES, STATES
from .serializers import AssetSerializer, ProfileSerializer


class InventoryPermission(BasePermission):
    def has_permission(self, request, view):
        if not request.user.is_authenticated or request.user.is_installer_user:
            return False
        return _has_perm(request, "can_manage_sites") or (
            request.method in ("GET", "HEAD", "OPTIONS") and _has_perm(request, "can_list_sites"))


def assets_for(user):
    sites = visible_sites(user)
    return (Asset.objects.filter(site__in=sites)
            .filter(Q(agent__isnull=True) | Q(agent__site__in=sites))
            .filter(Q(snmp_device__isnull=True) | Q(snmp_device__site__in=sites))
            .filter(Q(profile__isnull=True) | Q(profile__client_id__in=sites.values("client_id")))
            .select_related("site__client", "profile", "agent", "snmp_device"))


def filtered_assets(request):
    queryset = assets_for(request.user)
    for key in ("site", "profile"):
        if request.query_params.get(key):
            try:
                value = int(request.query_params[key])
            except ValueError:
                raise ValidationError({key: "Eine numerische ID ist erforderlich."})
            queryset = queryset.filter(**{key + "_id": value})
    for key in ("state", "category"):
        if request.query_params.get(key):
            queryset = queryset.filter(**{key: request.query_params[key]})
    query = request.query_params.get("search", "").strip()[:200]
    if query:
        queryset = queryset.filter(Q(name__icontains=query) | Q(inventory_number__icontains=query) |
                                   Q(serial_number__icontains=query) | Q(assigned_to__icontains=query) |
                                   Q(location__icontains=query) | Q(model_name__icontains=query))
    return queryset


class InventoryPagination(PageNumberPagination):
    page_size = 50


class Conflict(APIException):
    status_code = 409
    default_detail = "Der Datensatz wurde zwischenzeitlich geändert. Bitte neu laden."


def save_record(serializer, user):
    expected = serializer.validated_data.pop("expected_version", None)
    instance = serializer.instance
    if instance and expected != instance.version:
        raise Conflict()
    before = serializer.__class__(instance, context=serializer.context).data if instance else {}
    try:
        with transaction.atomic():
            obj = serializer.save(version=instance.version + 1 if instance else 1)
            if isinstance(obj, Asset):
                after = AssetSerializer(obj, context=serializer.context).data
                keys = [field for field in serializer.fields if not serializer.fields[field].read_only and field != "expected_version"]
                changes = {key: {"before": before.get(key), "after": after.get(key)}
                           for key in keys if before.get(key) != after.get(key)}
                AssetEvent.objects.create(asset=obj, actor=user, actor_name=user.username, changes=changes)
            return obj
    except IntegrityError:
        raise ValidationError("Inventarnummer, Quellenzuordnung oder Profilname ist bereits vergeben.")


class AssetList(generics.ListCreateAPIView):
    permission_classes = [InventoryPermission]
    serializer_class = AssetSerializer
    pagination_class = InventoryPagination

    def get_queryset(self):
        return filtered_assets(self.request).defer("snmp_device__switch_snapshot")

    def perform_create(self, serializer):
        save_record(serializer, self.request.user)


class AssetDetail(generics.RetrieveUpdateAPIView):
    permission_classes = [InventoryPermission]
    serializer_class = AssetSerializer

    def get_queryset(self):
        return assets_for(self.request.user)

    def update(self, request, *args, **kwargs):
        with transaction.atomic():
            asset = self.get_object()
            # Lock the base table only; nullable related joins cannot be locked on PostgreSQL.
            asset = Asset.objects.select_for_update().get(pk=asset.pk)
            serializer = self.get_serializer(asset, data=request.data, partial=kwargs.get("partial", False))
            serializer.is_valid(raise_exception=True)
            save_record(serializer, request.user)
            return Response(serializer.data)


class ProfileList(generics.ListCreateAPIView):
    permission_classes = [InventoryPermission]
    serializer_class = ProfileSerializer

    def get_queryset(self):
        return DeviceProfile.objects.filter(client_id__in=visible_sites(self.request.user).values("client_id"))

    def perform_create(self, serializer):
        save_record(serializer, self.request.user)


class ProfileDetail(generics.RetrieveUpdateAPIView):
    permission_classes = [InventoryPermission]
    serializer_class = ProfileSerializer

    def get_queryset(self):
        return DeviceProfile.objects.filter(client_id__in=visible_sites(self.request.user).values("client_id"))

    def update(self, request, *args, **kwargs):
        with transaction.atomic():
            profile = self.get_object()
            profile = DeviceProfile.objects.select_for_update().get(pk=profile.pk)
            serializer = self.get_serializer(profile, data=request.data, partial=kwargs.get("partial", False))
            serializer.is_valid(raise_exception=True)
            save_record(serializer, request.user)
            return Response(serializer.data)


class AssetHistory(APIView):
    permission_classes = [InventoryPermission]

    def get(self, request, pk):
        asset = get_object_or_404(assets_for(request.user), pk=pk)
        paginator = InventoryPagination()
        events = paginator.paginate_queryset(asset.events.values("id", "actor_name", "timestamp", "changes"), request, view=self)
        return paginator.get_paginated_response(events)


class Options(APIView):
    permission_classes = [InventoryPermission]

    def get(self, request):
        sites = visible_sites(request.user).select_related("client").order_by("client__name", "name")
        return Response({
            "can_manage": _has_perm(request, "can_manage_sites"),
            "sites": [{"id": s.pk, "name": s.name, "client_id": s.client_id, "client_name": s.client.name} for s in sites],
            "categories": [key for key, _ in CATEGORIES], "states": [key for key, _ in STATES],
        })


class Sources(APIView):
    permission_classes = [InventoryPermission]

    def get(self, request):
        try:
            site_id = int(request.query_params.get("site", ""))
        except ValueError:
            raise ValidationError({"site": "Standort erforderlich."})
        site = get_object_or_404(visible_sites(request.user), pk=site_id)
        return Response({
            "agents": list(Agent.objects.filter(site=site).order_by("hostname").values("id", "hostname", "monitoring_type", "asset__id")),
            "snmp_devices": list(SnmpDevice.objects.filter(site=site).order_by("name").values("id", "name", "device_type", "asset__id")),
        })


def source_serializer(request, source, kind):
    is_agent = kind == "agent"
    number = f"PC-{source.pk}" if is_agent else f"SNMP-{source.pk}"
    category = ("server" if source.monitoring_type == "server" else "computer") if is_agent else {
        "printer": "printer", "ups": "ups", "nas": "nas", "server": "server", "switch": "network", "firewall": "network",
    }.get(source.device_type, "other")
    return AssetSerializer(data={
        "site": source.site_id, kind: source.agent_id if is_agent else source.pk, "inventory_number": number,
        "name": source.hostname if is_agent else source.name, "category": category,
        "serial_number": (source.serial_number if is_agent else source.serial) or "",
    }, context={"request": request})


class AgentAsset(APIView):
    permission_classes = [InventoryPermission]

    def get(self, request, agent_id):
        agent = get_object_or_404(Agent.objects.filter(site__in=visible_sites(request.user)), agent_id=agent_id)
        asset = get_object_or_404(assets_for(request.user), agent=agent)
        return Response(AssetSerializer(asset, context={"request": request}).data)

    def post(self, request, agent_id):
        agent = get_object_or_404(Agent.objects.filter(site__in=visible_sites(request.user)), agent_id=agent_id)
        asset = assets_for(request.user).filter(agent=agent).first()
        created = asset is None
        if created:
            serializer = source_serializer(request, agent, "agent")
            serializer.is_valid(raise_exception=True)
            asset = save_record(serializer, request.user)
        return Response(AssetSerializer(asset, context={"request": request}).data, status=201 if created else 200)


class SnmpAsset(APIView):
    """Mirrors AgentAsset but for SNMP devices (printers/switches/UPS/...) --
    lazily gets or creates the linked inventory Asset for a single device,
    same pattern the mobile app already uses for TRMM agents."""

    permission_classes = [InventoryPermission]

    def get(self, request, device_id):
        device = get_object_or_404(
            SnmpDevice.objects.filter(site__in=visible_sites(request.user)), pk=device_id
        )
        asset = get_object_or_404(assets_for(request.user), snmp_device=device)
        return Response(AssetSerializer(asset, context={"request": request}).data)

    def post(self, request, device_id):
        device = get_object_or_404(
            SnmpDevice.objects.filter(site__in=visible_sites(request.user)), pk=device_id
        )
        asset = assets_for(request.user).filter(snmp_device=device).first()
        created = asset is None
        if created:
            serializer = source_serializer(request, device, "snmp_device")
            serializer.is_valid(raise_exception=True)
            asset = save_record(serializer, request.user)
        return Response(
            AssetSerializer(asset, context={"request": request}).data,
            status=201 if created else 200,
        )


class ImportSources(APIView):
    permission_classes = [InventoryPermission]

    def post(self, request):
        from rest_framework import serializers
        site_id = serializers.IntegerField(min_value=1).run_validation(request.data.get("site"))
        site = get_object_or_404(visible_sites(request.user), pk=site_id)
        created, existing, conflicts = 0, 0, []
        for kind, sources in [("agent", Agent.objects.filter(site=site)), ("snmp_device", SnmpDevice.objects.filter(site=site))]:
            for source in sources.iterator():
                if Asset.objects.filter(**{kind: source}).exists():
                    existing += 1
                    continue
                serializer = source_serializer(request, source, kind)
                number = serializer.initial_data["inventory_number"]
                if not serializer.is_valid():
                    conflicts.append(number)
                    continue
                try:
                    save_record(serializer, request.user)
                    created += 1
                except ValidationError:
                    conflicts.append(number)
        return Response({"created": created, "already_linked": existing, "conflicts": conflicts})


class Export(APIView):
    permission_classes = [InventoryPermission]

    def get(self, request):
        output = io.StringIO()
        writer = csv.writer(output, delimiter=";")
        writer.writerow(["Inventarnummer", "Name", "Kunde", "Standort", "Kategorie", "Status", "Profil", "Hersteller", "Modell", "Seriennummer", "Raum", "Zuständig", "Kaufdatum", "Garantieende", "Wartung fällig"])
        for asset in filtered_assets(request).iterator():
            values = [asset.inventory_number, asset.name, asset.site.client.name, asset.site.name, asset.category, asset.state,
                      asset.profile.name if asset.profile else "", asset.manufacturer, asset.model_name, asset.serial_number,
                      asset.location, asset.assigned_to, asset.purchase_date, asset.warranty_until, asset.maintenance_due]
            cells = [str(v) if v is not None else "" for v in values]
            writer.writerow(["'" + cell if cell.lstrip().startswith(("=", "+", "-", "@")) or cell.startswith(("\t", "\r", "\n")) else cell for cell in cells])
        response = HttpResponse("\ufeff" + output.getvalue(), content_type="text/csv; charset=utf-8")
        response["Content-Disposition"] = 'attachment; filename="inventar.csv"'
        return response


NAMEPLATE_MAX_BYTES = 10 * 1024 * 1024  # 10 MiB, matches attachment upload limit
NAMEPLATE_ALLOWED_TYPES = {"image/jpeg", "image/png", "image/gif", "image/webp"}

NAMEPLATE_PROMPT = (
    "You are reading a device nameplate/rating label photo for IT asset inventory. "
    "This may be any kind of equipment, including passive/non-networked items like "
    "monitors, projectors, server racks, cables, power supplies, or UPS units, not "
    "just computers. Extract every identifying detail you can read. Respond with "
    "ONLY a single JSON object (no markdown fences, no prose) with exactly these "
    "keys: manufacturer, model_name, serial_number, mac_address, manufacture_date, "
    "other_info, category_guess. Use a string value for anything you can read, or "
    "null if that field isn't present or legible on the label. other_info is a "
    "short free-text string for any other notable printed detail (part number, "
    "voltage, certification marks, etc.) that doesn't fit the other fields, or "
    "null if nothing else is relevant. category_guess must be exactly one of: "
    "computer, server, printer, network, ups, nas, display, phone, projector, "
    "rack, cable, power_supply, other -- pick the single best match for what kind "
    "of device this label is on, or \"other\" if genuinely unclear."
)


class ExtractNameplate(APIView):
    """Sends a device nameplate/label photo to the configured vision-capable
    LLM and returns extracted fields for the mobile app to pre-fill an asset
    create/edit form with. Never writes to an Asset itself -- the user still
    reviews and confirms the extracted values before saving.
    """

    permission_classes = [InventoryPermission]

    MAX_REQUESTS_PER_MINUTE = 10

    def _rate_limited(self, user_id: int) -> bool:
        # cache-backed so the limit holds across workers -- same pattern as
        # AIChatCompletion's limiter in core/views.py. A lower cap than that
        # one (30/min) since vision calls are more expensive per request.
        key = f"nameplate-extract-rate-{user_id}"
        try:
            count = cache.incr(key)
        except ValueError:
            cache.set(key, 1, timeout=60)
            count = 1
        return count > self.MAX_REQUESTS_PER_MINUTE

    def post(self, request):
        if self._rate_limited(request.user.id):
            raise APIException(
                f"Rate limit exceeded: max {self.MAX_REQUESTS_PER_MINUTE} nameplate scans per minute."
            )

        upload = request.FILES.get("image")
        if upload is None:
            raise ValidationError({"image": "No image uploaded."})
        if upload.content_type not in NAMEPLATE_ALLOWED_TYPES:
            raise ValidationError({"image": "Only JPEG/PNG/GIF/WEBP images are supported."})
        if upload.size > NAMEPLATE_MAX_BYTES:
            raise ValidationError({"image": "Image too large (max 10 MiB)."})

        # Don't trust the client-supplied content_type alone -- verify the
        # bytes really are a decodable image of a type we allow before
        # spending an LLM call (and API budget) on them.
        try:
            with Image.open(upload) as img:
                img.verify()
            upload.seek(0)
            with Image.open(upload) as img:
                real_format = (img.format or "").upper()
        except (UnidentifiedImageError, OSError):
            raise ValidationError({"image": "File is not a valid image."})
        if real_format not in {"JPEG", "PNG", "GIF", "WEBP"}:
            raise ValidationError({"image": "Only JPEG/PNG/GIF/WEBP images are supported."})
        upload.seek(0)

        settings = get_core_settings()
        if settings.ai_provider == "minimax":
            api_url = "https://api.minimax.io/v1/chat/completions"
            token = settings.minimax_token
            model = settings.minimax_model
            provider_label = "MiniMax"
        else:
            api_url = "https://api.openai.com/v1/chat/completions"
            token = settings.open_ai_token
            model = settings.open_ai_model
            provider_label = "Open AI"

        if not token:
            raise APIException(
                f"{provider_label} API key not configured (Global Settings > Open AI)."
            )

        image_b64 = base64.b64encode(upload.read()).decode("ascii")
        data_url = f"data:{upload.content_type};base64,{image_b64}"

        headers = {"Content-Type": "application/json", "Authorization": f"Bearer {token}"}
        payload = {
            "model": model,
            "messages": [
                {
                    "role": "user",
                    "content": [
                        {"type": "text", "text": NAMEPLATE_PROMPT},
                        {
                            "type": "image_url",
                            "image_url": {"url": data_url, "detail": "high"},
                        },
                    ],
                }
            ],
            "temperature": 0.1,
            "max_tokens": 1000,
            "n": 1,
            "stop": None,
        }

        try:
            response = requests.post(api_url, headers=headers, json=payload, timeout=60)
        except Exception as exc:
            raise APIException(f"{provider_label} request failed: {exc}")

        try:
            response_data = response.json()
        except ValueError:
            raise APIException(
                f"The {provider_label} API returned an unexpected response "
                f"(HTTP {response.status_code})."
            )

        if "error" in response_data:
            error = response_data["error"]
            message = error.get("message", error) if isinstance(error, dict) else error
            raise APIException(f"The {provider_label} API returned an error: {message}")

        if not response_data.get("choices"):
            raise APIException(
                f"The {provider_label} API returned no completion (HTTP {response.status_code})."
            )

        content = response_data["choices"][0]["message"]["content"]

        # Reasoning models like MiniMax-M3 prepend a <think>...</think>
        # block (or occasionally a markdown fence) before the JSON despite
        # being told to respond with ONLY JSON -- extract the outermost
        # {...} object defensively rather than assuming clean output.
        start = content.find("{")
        end = content.rfind("}")
        if start == -1 or end == -1 or end < start:
            raise APIException("The AI response did not contain JSON. Try a clearer photo.")
        text = content[start : end + 1]

        try:
            extracted = json.loads(text)
        except ValueError:
            raise APIException("The AI response could not be parsed as JSON. Try a clearer photo.")

        if not isinstance(extracted, dict):
            raise APIException("The AI response was not a JSON object. Try a clearer photo.")

        fields = (
            "manufacturer",
            "model_name",
            "serial_number",
            "mac_address",
            "manufacture_date",
            "other_info",
        )
        result = {key: extracted.get(key) for key in fields}
        valid_categories = {v for v, _ in CATEGORIES}
        category_guess = extracted.get("category_guess")
        result["category_guess"] = category_guess if category_guess in valid_categories else None
        return Response(result)
