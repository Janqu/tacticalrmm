from django.db import migrations, models


class Migration(migrations.Migration):
    dependencies = [("alerts", "0015_matrix_channels"), ("qdt_snmp", "0003_snmpdevice_email_alerts_snmpdevice_thresholds_and_more")]
    operations = [migrations.AddField(model_name="snmpdevice", name="matrix_channels", field=models.ManyToManyField(blank=True, to="alerts.matrixchannel"))]
