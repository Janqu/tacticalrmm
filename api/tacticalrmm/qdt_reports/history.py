import json

from rest_framework import generics, serializers
from rest_framework.exceptions import ValidationError
from rest_framework.pagination import PageNumberPagination
from rest_framework.permissions import IsAuthenticated
from rest_framework.renderers import JSONRenderer
from rest_framework.response import Response

from .models import ReportRun
from .permissions import ReportPermission, visible_sites
from .serializers import (
    ReportRunCreateSerializer,
    ReportRunSerializer,
    ReportRunDetailSerializer,
)
from .views import build_health_report


def accessible_runs(user):
    runs = ReportRun.objects.filter(owner=user)
    role = user.get_and_set_role_cache()
    if user.is_superuser or (role and role.is_superuser):
        return runs
    if not role or user.is_installer_user:
        return runs.none()
    clients = list(role.can_view_clients.values_list("pk", flat=True))
    sites = list(role.can_view_sites.values_list("pk", flat=True))
    if not clients and not sites:
        return runs
    allowed = visible_sites(user)
    client_ids = set(allowed.values_list("client_id", flat=True)) | set(clients)
    # Recheck the whole original scope. Never expose a partially authorized snapshot.
    return runs.filter(
        client_id__in=client_ids,
        site_ids__contained_by=list(allowed.values_list("pk", flat=True)),
    )


class HistoryPagination(PageNumberPagination):
    page_size = 25


class RunListView(generics.ListAPIView):
    permission_classes = [IsAuthenticated, ReportPermission]
    serializer_class = ReportRunSerializer
    pagination_class = HistoryPagination

    def get_queryset(self):
        return accessible_runs(self.request.user).defer("snapshot")

    def post(self, request):
        serializer = ReportRunCreateSerializer(data=request.data)
        serializer.is_valid(raise_exception=True)
        config = serializer.validated_data["configuration"]
        data = build_health_report(request, config["client_id"], config)
        # Snapshot content comes exclusively from the server, never from request JSON.
        snapshot = json.loads(JSONRenderer().render(data))
        run = ReportRun.objects.create(
            owner=request.user,
            client_id=config["client_id"],
            name=serializer.validated_data["name"],
            client_name=data["client"]["name"],
            configuration=config,
            site_ids=[site["id"] for site in data["site_scope"]],
            snapshot=snapshot,
        )
        return Response(ReportRunDetailSerializer(run).data, status=201)


class RunDetailView(generics.RetrieveDestroyAPIView):
    permission_classes = [IsAuthenticated, ReportPermission]
    serializer_class = ReportRunDetailSerializer

    def get_queryset(self):
        return accessible_runs(self.request.user)


def compare_runs(current, baseline):
    keys = ["monitoring_type", "patch_days", "template"]
    keys += {
        "inventory": ["ram_below_gb", "disk_free_below_percent"],
        "low_ram": ["ram_below_gb"],
        "low_disk": ["disk_free_below_percent"],
        "software": ["software_query"],
    }.get(current.configuration.get("template"), [])
    if (
        current.client_id != baseline.client_id
        or sorted(current.site_ids) != sorted(baseline.site_ids)
        or any(
            current.configuration.get(key) != baseline.configuration.get(key)
            for key in keys
        )
    ):
        raise ValidationError(
            "Reports must have the same client, site scope, template, device type and matching topic filters."
        )
    if baseline.created_at >= current.created_at:
        raise ValidationError("The baseline must be older than the selected report.")
    metrics = [
        "total_agents",
        "online",
        "offline",
        "overdue",
        "patches_pending",
        "patches_missing",
        "patches_installed_recently",
        "checks_failing",
        "open_alerts",
        "needs_reboot",
    ]
    if current.snapshot.get("topic"):
        metrics = [m["key"] for m in current.snapshot["topic"]["metrics"]]
    rows = []
    for key in metrics:
        before = baseline.snapshot["summary"].get(key)
        after = current.snapshot["summary"].get(key)
        if isinstance(before, (int, float)) and isinstance(after, (int, float)):
            rows.append(
                {"key": key, "before": before, "after": after, "delta": after - before}
            )
    collection, identifier = ("devices", "device_id") if current.configuration.get("template") == "printers" else ("agents", "agent_id")
    old_ids = {a[identifier] for a in baseline.snapshot.get(collection, [])}
    new_ids = {a[identifier] for a in current.snapshot.get(collection, [])}
    return {
        "baseline": ReportRunSerializer(baseline).data,
        "current": ReportRunSerializer(current).data,
        "metrics": rows,
        "devices_added": len(new_ids - old_ids),
        "devices_removed": len(old_ids - new_ids),
    }


class RunComparisonView(RunDetailView):
    http_method_names = ["get", "head", "options"]

    def get(self, request, *args, **kwargs):
        from django.shortcuts import get_object_or_404

        field = serializers.IntegerField(min_value=1)
        baseline_id = field.run_validation(request.query_params.get("baseline_id"))
        baseline = get_object_or_404(self.get_queryset(), pk=baseline_id)
        return Response(compare_runs(self.get_object(), baseline))
