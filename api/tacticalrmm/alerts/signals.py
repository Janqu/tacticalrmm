from django.db.models.signals import post_save
from django.dispatch import receiver

from .models import Alert


@receiver(post_save, sender=Alert)
def push_new_alert(sender, instance: Alert, created: bool, **kwargs):
    if not created or instance.hidden:
        # `hidden` alerts (e.g. the availability tracker in
        # create_or_return_availability_alert) are internal bookkeeping,
        # never meant to reach a human — same reasoning the web UI's
        # alert list already applies.
        return

    from agents.push import send_push_to_all

    where = (
        f"{instance.agent.client.name} / {instance.agent.site.name} / {instance.agent.hostname}"
        if instance.agent
        else (f"{instance.client.name} / {instance.site.name}" if instance.client else "")
    )
    send_push_to_all(
        title=f"{instance.severity.capitalize()} alert",
        body=f"{where}\n{instance.message or str(instance)}"[:200],
    )
