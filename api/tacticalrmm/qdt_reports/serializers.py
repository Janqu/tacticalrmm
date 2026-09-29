from rest_framework import serializers

from .models import ReportConfiguration, ReportRun


REPORT_TEMPLATES = [
    "health", "inventory", "patches", "issues",
    "software", "low_ram", "low_disk", "reboots", "offline", "printers",
]


class ReportOptionsSerializer(serializers.Serializer):
    template = serializers.ChoiceField(choices=REPORT_TEMPLATES, default="health")
    ram_below_gb = serializers.IntegerField(min_value=1, max_value=4096, default=8)
    disk_free_below_percent = serializers.IntegerField(min_value=1, max_value=100, default=10)
    software_query = serializers.CharField(max_length=120, allow_blank=True, default="")

    site_id = serializers.IntegerField(min_value=1, required=False, allow_null=True)
    monitoring_type = serializers.ChoiceField(
        choices=["all", "server", "workstation"], default="all"
    )
    patch_days = serializers.IntegerField(min_value=1, max_value=365, default=30)


class ConfigurationOptionsSerializer(ReportOptionsSerializer):
    client_id = serializers.IntegerField(min_value=1, allow_null=True, default=None)
    template = serializers.ChoiceField(
        choices=REPORT_TEMPLATES
    )
    sections = serializers.ListField(
        child=serializers.ChoiceField(
            choices=["summary", "recommendations", "agents", "alerts"]
        ),
        allow_empty=False,
        max_length=4,
    )


class ReportConfigurationSerializer(serializers.ModelSerializer):
    configuration = ConfigurationOptionsSerializer()

    class Meta:
        model = ReportConfiguration
        fields = ["id", "name", "configuration", "updated_at"]
        read_only_fields = ["id", "updated_at"]


class ReportRunCreateSerializer(serializers.Serializer):
    name = serializers.CharField(max_length=120)
    configuration = ConfigurationOptionsSerializer()

    def validate_configuration(self, value):
        if value.get("client_id") is None:
            raise serializers.ValidationError(
                "A client is required to archive a report."
            )
        return value


class ReportRunSerializer(serializers.ModelSerializer):
    class Meta:
        model = ReportRun
        fields = ["id", "name", "client_name", "configuration", "created_at"]
        read_only_fields = fields


class ReportRunDetailSerializer(ReportRunSerializer):
    class Meta(ReportRunSerializer.Meta):
        fields = ReportRunSerializer.Meta.fields + ["snapshot"]
        read_only_fields = fields
