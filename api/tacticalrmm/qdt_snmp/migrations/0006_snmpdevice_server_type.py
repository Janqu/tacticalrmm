from django.db import migrations, models


class Migration(migrations.Migration):

    dependencies = [
        ("qdt_snmp", "0005_snmpdevice_probe_agent"),
    ]

    operations = [
        migrations.AlterField(
            model_name="snmpdevice",
            name="device_type",
            field=models.CharField(
                choices=[
                    ("printer", "Printer"),
                    ("ups", "UPS"),
                    ("switch", "Switch"),
                    ("firewall", "Firewall"),
                    ("nas", "NAS"),
                    ("server", "Server (iLO/BMC)"),
                    ("other", "Other"),
                ],
                default="printer",
                max_length=20,
            ),
        ),
    ]
