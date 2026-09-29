from django.db import migrations, models


class Migration(migrations.Migration):
    dependencies = [("qdt_snmp", "0007_snmpdevicepreset")]
    operations = [migrations.AddField(
        model_name="snmpdevice", name="switch_snapshot",
        field=models.JSONField(default=dict, blank=True),
    )]
