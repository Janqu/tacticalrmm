from django.utils import timezone as djangotime

from agents.models import Agent
from tacticalrmm.celery import app

from .models import Alert


@app.task
def unsnooze_alerts() -> str:
    Alert.objects.filter(snoozed=True, snooze_until__lte=djangotime.now()).update(
        snoozed=False, snooze_until=None
    )

    return "ok"


@app.task
def cache_agents_alert_template() -> str:
    for agent in Agent.objects.only(
        "pk", "site", "policy", "alert_template"
    ).select_related("site", "policy", "alert_template"):
        agent.set_alert_template()

    return "ok"


@app.task
def prune_resolved_alerts(older_than_days: int) -> str:
    Alert.objects.filter(resolved=True).filter(
        alert_time__lt=djangotime.now() - djangotime.timedelta(days=older_than_days)
    ).delete()

    return "ok"


@app.task(bind=True, max_retries=3)
def deliver_matrix_notification(self, pk):
    from .matrix import deliver
    from .matrix_transport import MatrixError
    from .models import MatrixDelivery
    try:
        error = deliver(pk)
        if error:
            raise MatrixError(error)
    except MatrixDelivery.DoesNotExist:
        return
    except MatrixError as exc:
        raise self.retry(exc=exc, countdown=60 * (self.request.retries + 1))


@app.task
def dispatch_pending_matrix():
    from .models import MatrixDelivery
    for pk in MatrixDelivery.objects.filter(sent_at=None, last_error="", channel__enabled=True).values_list("pk", flat=True)[:100]:
        deliver_matrix_notification.delay(pk)
