import logging

from django.db.models import Q
from django.utils import timezone

from tacticalrmm.celery import app
from tacticalrmm.utils import get_core_settings

from .models import Asset

logger = logging.getLogger(__name__)

# how far ahead an upcoming warranty/maintenance date is announced
LOOKAHEAD_DAYS = 30

# assets in these states are done with their lifecycle; no point reminding
# anyone their warranty on a disposed monitor is expiring
_EXCLUDED_STATES = ("retired", "disposed")


def _due_line(asset, field_label, due_date):
    where = f"{asset.site.client.name} / {asset.site.name}"
    overdue = due_date < timezone.localdate()
    status = "ÜBERFÄLLIG" if overdue else "bald fällig"
    return (
        f"- [{status}] {asset.inventory_number} · {asset.name} ({where}) — "
        f"{field_label}: {due_date.isoformat()}"
    )


@app.task
def send_maintenance_due_digest():
    """
    Runs daily. Finds inventory assets whose warranty or maintenance date
    has entered the lookahead window (or is already overdue) and mails a
    single digest to the configured alert recipients, reusing whatever
    email is already set up for the rest of the app.

    Dedup works off "notified_for": we record which exact date value we
    last sent a reminder for. Editing the asset to push the date out
    clears that match and re-arms the reminder; leaving it unchanged
    never re-sends, even while it sits overdue indefinitely.
    """
    horizon = timezone.localdate() + timezone.timedelta(days=LOOKAHEAD_DAYS)

    assets = (
        Asset.objects.exclude(state__in=_EXCLUDED_STATES)
        .select_related("site", "site__client")
        .filter(
            Q(warranty_until__isnull=False, warranty_until__lte=horizon)
            | Q(maintenance_due__isnull=False, maintenance_due__lte=horizon)
        )
    )

    lines = []
    to_update = []
    for asset in assets:
        touched = False

        if (
            asset.warranty_until
            and asset.warranty_until <= horizon
            and asset.warranty_notified_for != asset.warranty_until
        ):
            lines.append(_due_line(asset, "Garantie bis", asset.warranty_until))
            asset.warranty_notified_for = asset.warranty_until
            touched = True

        if (
            asset.maintenance_due
            and asset.maintenance_due <= horizon
            and asset.maintenance_notified_for != asset.maintenance_due
        ):
            lines.append(_due_line(asset, "Wartung fällig", asset.maintenance_due))
            asset.maintenance_notified_for = asset.maintenance_due
            touched = True

        if touched:
            to_update.append(asset)

    if not lines:
        return

    lines.sort()
    body = (
        f"Inventar-Erinnerung ({len(lines)} Eintrag/Einträge, "
        f"Vorlauf {LOOKAHEAD_DAYS} Tage):\n\n" + "\n".join(lines)
    )

    core = get_core_settings()
    _, sent_ok = core.send_mail(
        subject="QDT Inventar: Garantie-/Wartungstermine",
        body=body,
    )

    if not sent_ok:
        logger.warning(
            "send_maintenance_due_digest: no email recipients configured, "
            "skipping notified_for update so this retries once mail is set up"
        )
        return

    Asset.objects.bulk_update(
        to_update, ["warranty_notified_for", "maintenance_notified_for"]
    )
