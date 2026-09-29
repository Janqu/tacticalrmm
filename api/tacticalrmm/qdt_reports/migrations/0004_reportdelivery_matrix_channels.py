from django.db import migrations, models


class Migration(migrations.Migration):

    dependencies = [
        ("alerts", "0015_matrix_channels"),
        ("qdt_reports", "0003_reportdelivery"),
    ]

    operations = [
        migrations.AddField(
            model_name="reportdelivery",
            name="matrix_channels",
            field=models.ManyToManyField(blank=True, to="alerts.matrixchannel"),
        ),
    ]
