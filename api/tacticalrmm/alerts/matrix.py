from django.db import transaction
from django.utils import timezone

from .matrix_transport import MatrixError, send_message


def agent_channels(agent, template=None):
    channels = agent.matrix_channels.all()
    if template:
        channels = channels | template.matrix_channels.all()
    return channels.distinct()


def channel_token(channel):
    from core.models import GlobalKVStore
    token = GlobalKVStore.objects.filter(name=channel.token_key).values_list("value", flat=True).first()
    if not token:
        raise MatrixError("Der globale Schlüssel für den Bot-Token fehlt oder ist leer.")
    return token


def queue_matrix_alert(alert, channels, resolved=False):
    from .models import MatrixDelivery
    from .tasks import deliver_matrix_notification
    if alert.snoozed or (alert.agent and alert.agent.maintenance_mode):
        return
    for channel in channels.filter(enabled=True):
        if not resolved and alert.severity not in channel.severities:
            continue
        if resolved and (not channel.send_resolved or not MatrixDelivery.objects.filter(
                alert=alert, channel=channel, event__startswith="failure:").exists()):
            continue
        agent = alert.agent
        where = f"{agent.client.name} / {agent.site.name} / {agent.hostname}" if agent else "SNMP"
        body = f"{'Entwarnung' if resolved else 'Alarm'} · {alert.severity}\n{where}\n{alert.message or str(alert)}\nAlert #{alert.pk}"
        delivery, created = MatrixDelivery.objects.get_or_create(
            channel=channel, alert=alert, event="resolved" if resolved else f"failure:{alert.severity}",
            defaults={"body": body[:12000]},
        )
        if created:
            transaction.on_commit(lambda pk=delivery.pk: deliver_matrix_notification.delay(pk), robust=True)


def deliver(pk):
    from .models import MatrixDelivery
    # Serialize retries for the same notification. HTTP timeout bounds the lock.
    with transaction.atomic():
        delivery = MatrixDelivery.objects.select_for_update().select_related("channel").get(pk=pk)
        if delivery.sent_at or not delivery.channel.enabled:
            return
        if delivery.event == "resolved" and MatrixDelivery.objects.filter(
                alert=delivery.alert, channel=delivery.channel, event__startswith="failure:", sent_at=None).exists():
            delivery.last_error = "Alarmversand noch nicht abgeschlossen; Entwarnung wartet."
            delivery.save(update_fields=["last_error"])
            return delivery.last_error
        try:
            send_message(delivery.channel.homeserver, delivery.channel.room_id,
                         channel_token(delivery.channel), delivery.body, delivery.transaction_id)
        except MatrixError as exc:
            delivery.last_error = str(exc)
            delivery.save(update_fields=["last_error"])
            return str(exc)
        delivery.sent_at = timezone.now()
        delivery.last_error = ""
        delivery.save(update_fields=["sent_at", "last_error"])
