from datetime import datetime, timedelta, timezone
from types import SimpleNamespace
from zoneinfo import ZoneInfo

from django.utils import timezone as djangotime
from rest_framework import generics, serializers
from rest_framework.exceptions import PermissionDenied
from rest_framework.permissions import IsAuthenticated

from .models import ReportDelivery
from .permissions import ReportPermission, visible_sites
from .serializers import ConfigurationOptionsSerializer
from .views import build_health_report


def next_occurrence(values, after):
    zone = ZoneInfo(values["timezone"])
    start = after.astimezone(zone).date()
    for offset in range(367):
        day = start + timedelta(days=offset)
        if values["frequency"] == "weekly" and day.weekday() != values["weekday"]:
            continue
        if values["frequency"] == "monthly" and day.day != values["month_day"]:
            continue
        local = datetime.combine(day, values["run_time"], zone)
        candidate = local.astimezone(timezone.utc)
        # Skip nonexistent spring-forward times; use the first autumn occurrence.
        if candidate.astimezone(zone).replace(tzinfo=None) != local.replace(tzinfo=None):
            continue
        if candidate > after:
            return candidate
    raise ValueError("No occurrence found")


def delivery_report(user, configuration, required_sites=None):
    # Delivery must use current DB permissions, never the ten-minute role cache.
    user.get_and_set_role_cache = lambda: user.role
    request = SimpleNamespace(user=user, method="POST")
    if not user.is_active or not ReportPermission().has_permission(request, None):
        raise PermissionDenied("Report management permission is required.")
    if required_sites is not None:
        allowed = set(visible_sites(user).values_list("pk", flat=True))
        if not set(required_sites).issubset(allowed):
            raise PermissionDenied("Original site scope is no longer accessible.")
    return build_health_report(request, configuration["client_id"], configuration)


class ReportDeliverySerializer(serializers.ModelSerializer):
    configuration = ConfigurationOptionsSerializer()
    recipients = serializers.ListField(
        child=serializers.EmailField(max_length=254), allow_empty=False, max_length=20
    )
    weekday = serializers.IntegerField(min_value=0, max_value=6, default=0)
    month_day = serializers.IntegerField(min_value=1, max_value=31, default=1)

    class Meta:
        model = ReportDelivery
        fields = [
            "id", "name", "configuration", "recipients", "matrix_channels", "enabled",
            "frequency", "run_time", "timezone", "weekday", "month_day", "next_run_at",
            "last_attempt_at", "last_sent_at", "last_status", "last_error",
        ]
        read_only_fields = [
            "id", "next_run_at", "last_attempt_at", "last_sent_at", "last_status",
            "last_error",
        ]

    def validate_name(self, value):
        if "\r" in value or "\n" in value:
            raise serializers.ValidationError("Name must be a single line.")
        return value

    def validate_timezone(self, value):
        try:
            ZoneInfo(value)
        except (KeyError, ValueError):
            raise serializers.ValidationError("Unknown IANA timezone.")
        return value

    def validate_run_time(self, value):
        if value.second or value.microsecond:
            raise serializers.ValidationError("Use hour and minute only.")
        return value

    def validate(self, attrs):
        config = attrs.get("configuration", self.instance.configuration if self.instance else {})
        if not config.get("client_id"):
            raise serializers.ValidationError({"configuration": "A client is required."})
        # Nested partial updates must still supply a complete configuration.
        validator = ConfigurationOptionsSerializer(data=config)
        validator.is_valid(raise_exception=True)
        attrs["configuration"] = validator.validated_data
        report = delivery_report(self.context["request"].user, attrs["configuration"])
        attrs["site_ids"] = [site["id"] for site in report["site_scope"]]
        values = {
            key: attrs.get(key, getattr(self.instance, key, default))
            for key, default in [
                ("frequency", "daily"), ("run_time", None),
                ("timezone", "Europe/Berlin"), ("weekday", 0), ("month_day", 1),
            ]
        }
        attrs["next_run_at"] = next_occurrence(values, djangotime.now())
        return attrs


class DeliveryListView(generics.ListCreateAPIView):
    permission_classes = [IsAuthenticated, ReportPermission]
    serializer_class = ReportDeliverySerializer

    def get_queryset(self):
        return ReportDelivery.objects.filter(owner=self.request.user)

    def perform_create(self, serializer):
        serializer.save(owner=self.request.user)


class DeliveryDetailView(generics.RetrieveUpdateDestroyAPIView):
    permission_classes = [IsAuthenticated, ReportPermission]
    serializer_class = ReportDeliverySerializer

    def get_queryset(self):
        return ReportDelivery.objects.filter(owner=self.request.user)
