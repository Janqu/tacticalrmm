from django.db import migrations, models


class Migration(migrations.Migration):
    dependencies = [("qdt_inventory", "0002_assetattachment")]
    operations = [
        migrations.AddField(
            model_name="asset",
            name="warranty_notified_for",
            field=models.DateField(blank=True, null=True),
        ),
        migrations.AddField(
            model_name="asset",
            name="maintenance_notified_for",
            field=models.DateField(blank=True, null=True),
        ),
    ]
