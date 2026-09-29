# Generated for QDT customization

from django.db import migrations, models


class Migration(migrations.Migration):

    dependencies = [
        ("core", "0055_aichatsession_aichatmessage"),
    ]

    operations = [
        migrations.AddField(
            model_name="coresettings",
            name="ai_chat_enabled",
            field=models.BooleanField(default=False),
        ),
    ]
