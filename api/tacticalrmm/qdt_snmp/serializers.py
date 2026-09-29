import ipaddress
import math
import re

from rest_framework import serializers

from core.serializers import mask_token
from agents.models import Agent

from .models import SnmpDevice, SnmpDevicePreset, SnmpReading

OID_RE = re.compile(r"^\d+(\.\d+)+$")
ALLOWED_MAP_KEYS = {"oid", "max_oid", "scale"}
ALLOWED_THRESHOLD_KEYS = {"warning", "error", "direction"}


def validate_host(value):
    try:
        ipaddress.ip_address(value)
    except ValueError:
        if not re.fullmatch(
            r"(?=.{1,253}\.?$)[a-zA-Z0-9_]([a-zA-Z0-9_-]{0,61}[a-zA-Z0-9_])?"
            r"(\.[a-zA-Z0-9_]([a-zA-Z0-9_-]{0,61}[a-zA-Z0-9_])?)*\.?", value
        ):
            raise serializers.ValidationError("A valid IP address or hostname is required.")
    return value


def validate_probe_community(value):
    if value.startswith("-") or "{{" in value or "}}" in value or "\n" in value or "\r" in value:
        raise serializers.ValidationError("Community contains unsupported argument/template syntax.")
    return value


class ProbeConnectionSerializer(serializers.Serializer):
    probe_agent = serializers.IntegerField(min_value=1, required=False, allow_null=True)
    site = serializers.IntegerField(min_value=1)
    port = serializers.IntegerField(min_value=1, max_value=65535, default=161)
    community = serializers.CharField(max_length=255, default="public",
                                      validators=[validate_probe_community])


class ProbeAgentSerializer(serializers.Serializer):
    agent_id = serializers.IntegerField(min_value=1, required=False)


def _is_number(value) -> bool:
    """NaN and infinity are floats, so isinstance alone lets them through. A NaN
    factor would silently turn every reading from that metric into garbage."""
    return (
        isinstance(value, (int, float))
        and not isinstance(value, bool)
        and math.isfinite(value)
    )


def validate_thresholds(value):
    """A typo here means an alert that never fires, which nobody notices."""
    if not isinstance(value, dict):
        raise serializers.ValidationError("thresholds must be an object")

    if len(value) > 64:
        raise serializers.ValidationError("At most 64 metrics are supported.")
    for metric, spec in value.items():
        if not isinstance(metric, str) or not metric or len(metric) > 100:
            raise serializers.ValidationError("Metric names must contain 1–100 characters.")
        if not isinstance(spec, dict):
            raise serializers.ValidationError(f"{metric}: entry must be an object")
        unknown = set(spec) - ALLOWED_THRESHOLD_KEYS
        if unknown:
            raise serializers.ValidationError(
                f"{metric}: unknown keys {sorted(unknown)}, allowed are {sorted(ALLOWED_THRESHOLD_KEYS)}"
            )
        if not {"warning", "error"} & set(spec):
            raise serializers.ValidationError(f"{metric}: needs a warning or an error level")
        for level in ("warning", "error"):
            if level in spec and not _is_number(spec[level]):
                raise serializers.ValidationError(f"{metric}: {level} must be a finite number")
        if spec.get("direction", "below") not in ("below", "above"):
            raise serializers.ValidationError(f"{metric}: direction must be below or above")
        if "warning" in spec and "error" in spec:
            below = spec.get("direction", "below") == "below"
            if (below and spec["error"] > spec["warning"]) or (not below and spec["error"] < spec["warning"]):
                raise serializers.ValidationError(f"{metric}: error must be beyond the warning threshold.")

    return value


def validate_metric_map(value):
    """Garbage here would silently produce wrong readings, so reject it at the door."""
    if not isinstance(value, dict):
        raise serializers.ValidationError("metric_map must be an object")

    if len(value) > 64:
        raise serializers.ValidationError("At most 64 metrics are supported.")
    for metric, spec in value.items():
        if not isinstance(metric, str) or not metric or len(metric) > 100:
            raise serializers.ValidationError("Metric names must contain 1–100 characters.")
        if not isinstance(spec, dict):
            raise serializers.ValidationError(f"{metric}: entry must be an object")

        unknown = set(spec) - ALLOWED_MAP_KEYS
        if unknown:
            raise serializers.ValidationError(
                f"{metric}: unknown keys {sorted(unknown)}, allowed are {sorted(ALLOWED_MAP_KEYS)}"
            )
        for key in ("oid", "max_oid"):
            if key in spec and (not isinstance(spec[key], str) or not OID_RE.fullmatch(spec[key])):
                raise serializers.ValidationError(f"{metric}: {key} is not a dotted OID")
        if "oid" not in spec:
            raise serializers.ValidationError(f"{metric}: oid is required")
        if "scale" in spec and not _is_number(spec["scale"]):
            raise serializers.ValidationError(f"{metric}: scale must be a finite number")

    return value


class SnmpDeviceSerializer(serializers.ModelSerializer):
    """Dashboard-facing. The community string is masked on read, same convention as
    the AI provider tokens in CoreSettings."""

    probe_agent = serializers.PrimaryKeyRelatedField(queryset=Agent.objects.all(), required=False, allow_null=True)
    probe_agent_name = serializers.ReadOnlyField(source="probe_agent.hostname")
    ip = serializers.CharField(max_length=253, validators=[validate_host])
    port = serializers.IntegerField(min_value=1, max_value=65535, default=161)
    offline_minutes = serializers.IntegerField(min_value=1, max_value=10080, default=30)
    status = serializers.ReadOnlyField()
    site_name = serializers.ReadOnlyField(source="site.name")
    client_name = serializers.ReadOnlyField(source="site.client.name")

    class Meta:
        model = SnmpDevice
        fields = (
            "id",
            "probe_agent",
            "probe_agent_name",
            "site",
            "site_name",
            "client_name",
            "name",
            "device_type",
            "ip",
            "port",
            "community",
            "enabled",
            "description",
            "offline_minutes",
            "metric_map",
            "thresholds",
            "email_alerts",
            "matrix_channels",
            "model_name",
            "serial",
            "last_seen",
            "last_error",
            "switch_snapshot",
            "status",
        )
        read_only_fields = ("model_name", "serial", "last_seen", "last_error", "switch_snapshot")

    def validate(self, attrs):
        site = attrs.get("site", getattr(self.instance, "site", None))
        agent = attrs.get("probe_agent", getattr(self.instance, "probe_agent", None))
        if agent and site and agent.site_id != site.pk:
            raise serializers.ValidationError({"probe_agent": "Agent must belong to the device site."})
        return attrs

    def validate_metric_map(self, value):
        return validate_metric_map(value)

    def validate_thresholds(self, value):
        return validate_thresholds(value)

    def to_representation(self, instance):
        ret = super().to_representation(instance)
        ret["community"] = mask_token(instance.community)
        return ret

    def validate_community(self, value):
        # the value comes back masked, so an unchanged one means "keep what is stored"
        if self.instance is not None and value and "•" in value:
            return self.instance.community
        return validate_probe_community(value)


class SnmpDevicePresetSerializer(serializers.ModelSerializer):
    class Meta:
        model = SnmpDevicePreset
        fields = ("id", "name", "device_type", "metric_map", "thresholds", "created_time")
        read_only_fields = ("id", "created_time")

    def validate_name(self, value):
        value = value.strip()
        if not value:
            raise serializers.ValidationError("Name is required.")
        return value

    def validate_metric_map(self, value):
        return validate_metric_map(value)

    def validate_thresholds(self, value):
        return validate_thresholds(value)


class SnmpProbeDeviceSerializer(serializers.ModelSerializer):
    """Probe-facing. Deliberately returns the community in the clear — the probe needs
    it to talk SNMP. Only reachable with a key scoped to the site."""

    class Meta:
        model = SnmpDevice
        fields = ("id", "name", "device_type", "ip", "port", "community", "metric_map")


class SnmpReadingSerializer(serializers.ModelSerializer):
    class Meta:
        model = SnmpReading
        fields = ("metric", "value", "text", "timestamp")


def validate_switch_snapshot(value):
    """Bounded wire format: keep exact counters and reject arbitrary JSON trees."""
    def reject():
        raise serializers.ValidationError("Invalid switch snapshot (maximum 256 entries per table).")

    def number(value, maximum=2**32-1, minimum=0):
        return type(value) is int and minimum <= value <= maximum

    if not isinstance(value, dict) or set(value) != {"ports", "poe_ports", "poe_power", "incomplete"} or type(value["incomplete"]) is not bool:
        reject()
    fields = {"index", "name", "alias", "if_type", "admin_status", "oper_status", "speed_mbps",
              "in_octets", "out_octets", "in_errors", "out_errors", "in_discards", "out_discards"}
    for table in ("ports", "poe_ports", "poe_power"):
        rows = value[table]
        if not isinstance(rows, list) or len(rows) > 256:
            reject()
        seen = set()
        for row in rows:
            if not isinstance(row, dict):
                reject()
            if table == "ports":
                if not {"index", "name"} <= set(row) or set(row) - fields or not number(row["index"], 2147483647, 1):
                    reject()
                key = row["index"]
                for field, item in row.items():
                    if field in ("name", "alias"):
                        if not isinstance(item, str) or len(item) > 255:
                            reject()
                    elif field.endswith("octets"):
                        if not isinstance(item, str) or not re.fullmatch(r"[0-9]{1,20}", item) or int(item) > 2**64-1:
                            reject()
                    elif not number(item, {"admin_status": 3, "oper_status": 7}.get(field, 2**32-1), 1 if field in ("admin_status", "oper_status") else 0):
                        reject()
            else:
                expected = {"group", "port", "status"} if table == "poe_ports" else {"group", "watts"}
                if set(row) != expected or not number(row["group"], 2147483647, 1):
                    reject()
                if table == "poe_ports":
                    if not number(row["port"], 2147483647, 1) or not number(row["status"], 6, 1):
                        reject()
                elif not number(row["watts"]):
                    reject()
                key = (row["group"], row.get("port"))
            if key in seen:
                reject()
            seen.add(key)
    return value


class SnmpIngestSerializer(serializers.Serializer):
    """What a probe posts back after polling. Unknown device ids are rejected rather
    than ignored, so a misconfigured probe fails loudly."""

    switch_snapshot = serializers.JSONField(required=False, validators=[validate_switch_snapshot])
    id = serializers.IntegerField()
    reachable = serializers.BooleanField()
    model_name = serializers.CharField(
        required=False, allow_blank=True, allow_null=True, max_length=255
    )
    serial = serializers.CharField(
        required=False, allow_blank=True, allow_null=True, max_length=255
    )
    error = serializers.CharField(
        required=False, allow_blank=True, allow_null=True, max_length=2000
    )
    metrics = serializers.DictField(
        child=serializers.FloatField(allow_null=True), required=False
    )

    # a buggy or compromised probe must not be able to 500 the ingest or flood it
    MAX_METRICS = 64
    METRIC_NAME_MAX = 100  # matches SnmpReading.metric

    def validate_metrics(self, value):
        if len(value) > self.MAX_METRICS:
            raise serializers.ValidationError(
                f"too many metrics, max {self.MAX_METRICS}"
            )
        for metric, reading in value.items():
            if len(metric) > self.METRIC_NAME_MAX:
                raise serializers.ValidationError(
                    f"metric name longer than {self.METRIC_NAME_MAX} chars"
                )
            # DRF's json parser accepts NaN/Infinity, and a NaN stored as a reading
            # breaks the dashboard's json later
            if reading is not None and not math.isfinite(reading):
                raise serializers.ValidationError(f"{metric}: value must be finite")
        return value
