from django.db import migrations, models


class Migration(migrations.Migration):
    dependencies = [
        ("agents", "0062_agent_default_shell_agent_default_shell_custom"),
        ("alerts", "0015_matrix_channels"),
    ]
    operations = [migrations.AddField(
        model_name="agent", name="matrix_channels",
        field=models.ManyToManyField(blank=True, to="alerts.matrixchannel"),
    )]
