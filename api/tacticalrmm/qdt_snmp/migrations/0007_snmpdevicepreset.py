from django.db import migrations, models


class Migration(migrations.Migration):

    dependencies = [
        ("qdt_snmp", "0006_snmpdevice_server_type"),
    ]

    operations = [
        migrations.CreateModel(
            name="SnmpDevicePreset",
            fields=[
                ("id", models.AutoField(auto_created=True, primary_key=True, serialize=False, verbose_name="ID")),
                ("name", models.CharField(max_length=120)),
                ("device_type", models.CharField(choices=[
                    ("printer", "Printer"), ("ups", "UPS"), ("switch", "Switch"),
                    ("firewall", "Firewall"), ("nas", "NAS"), ("server", "Server (iLO/BMC)"),
                    ("other", "Other"),
                ], max_length=20)),
                ("metric_map", models.JSONField(blank=True, default=dict)),
                ("thresholds", models.JSONField(blank=True, default=dict)),
                ("created_time", models.DateTimeField(auto_now_add=True)),
            ],
            options={
                "ordering": ["device_type", "name"],
            },
        ),
    ]
