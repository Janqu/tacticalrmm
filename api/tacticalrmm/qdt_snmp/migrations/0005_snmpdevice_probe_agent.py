from django.db import migrations, models
import django.db.models.deletion

class Migration(migrations.Migration):
    dependencies = [("agents", "0062_agent_default_shell_agent_default_shell_custom"), ("qdt_snmp", "0004_matrix_channels")]
    operations = [migrations.AddField(model_name="snmpdevice", name="probe_agent",
        field=models.ForeignKey(to="agents.agent", null=True, blank=True,
        related_name="snmp_devices_to_poll", on_delete=django.db.models.deletion.PROTECT))]
