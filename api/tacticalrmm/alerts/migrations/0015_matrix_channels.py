import uuid
from django.db import migrations, models
import django.db.models.deletion


class Migration(migrations.Migration):
    dependencies = [("alerts", "0014_alerttemplate_action_rest_alerttemplate_action_type_and_more")]
    operations = [
        migrations.CreateModel(name="MatrixChannel", fields=[
            ("id", models.AutoField(auto_created=True, primary_key=True, serialize=False, verbose_name="ID")),
            ("name", models.CharField(max_length=120)),
            ("homeserver", models.URLField(max_length=500)),
            ("room_id", models.CharField(max_length=255)),
            ("token_key", models.CharField(max_length=25)),
            ("enabled", models.BooleanField(default=False)),
            ("severities", models.JSONField(default=list)),
            ("send_resolved", models.BooleanField(default=True)),
        ]),
        migrations.AddField(model_name="alerttemplate", name="matrix_channels", field=models.ManyToManyField(blank=True, to="alerts.matrixchannel")),
        migrations.CreateModel(name="MatrixDelivery", fields=[
            ("id", models.AutoField(auto_created=True, primary_key=True, serialize=False, verbose_name="ID")),
            ("event", models.CharField(max_length=40)),
            ("transaction_id", models.UUIDField(default=uuid.uuid4, unique=True, editable=False)),
            ("body", models.TextField()),
            ("sent_at", models.DateTimeField(null=True, blank=True)),
            ("last_error", models.CharField(max_length=255, blank=True)),
            ("channel", models.ForeignKey(on_delete=django.db.models.deletion.CASCADE, to="alerts.matrixchannel")),
            ("alert", models.ForeignKey(on_delete=django.db.models.deletion.CASCADE, to="alerts.alert")),
        ], options={"constraints": [models.UniqueConstraint(fields=("channel", "alert", "event"), name="matrix_delivery_once")]}),
    ]
