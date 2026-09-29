from html import escape
import logging
import uuid

from django.contrib.auth import get_user_model
from django.db import transaction
from django.utils import timezone
from rest_framework.exceptions import APIException

from alerts.matrix import channel_token
from alerts.matrix_transport import MatrixError, send_message
from tacticalrmm.celery import app
from tacticalrmm.utils import get_core_settings

from .delivery import delivery_report, next_occurrence
from .models import ReportDelivery

logger = logging.getLogger(__name__)


def notify_matrix_channels(delivery, status, error):
    # Best-effort: the report itself only goes out by email, Matrix just announces it.
    body = (
        f"QDT Reports: „{delivery.name}“ wurde per E-Mail versendet."
        if status == "sent"
        else f"QDT Reports: „{delivery.name}“ konnte nicht versendet werden. {error}".strip()
    )
    for channel in delivery.matrix_channels.filter(enabled=True):
        try:
            send_message(
                channel.homeserver, channel.room_id, channel_token(channel), body, uuid.uuid4()
            )
        except (MatrixError, ValueError):
            logger.exception(
                "Matrix notification failed for report delivery %s, channel %s",
                delivery.pk, channel.pk,
            )


def render_report(name, config, report):
    def table(headers, rows):
        return "<table><thead><tr>" + "".join(
            f"<th>{escape(str(h))}</th>" for h in headers
        ) + "</tr></thead><tbody>" + "".join(
            "<tr>" + "".join(f"<td>{escape(str(v))}</td>" for v in row) + "</tr>"
            for row in rows
        ) + "</tbody></table>"

    parts = [
        '<!doctype html><html lang="de"><meta charset="utf-8">',
        "<title>" + escape(name) + "</title>",
        "<style>body{font:14px Arial;margin:32px;color:#18212b}"
        "table{border-collapse:collapse;width:100%;margin-bottom:24px}"
        "th,td{text-align:left;padding:8px;border-bottom:1px solid #ccc}"
        "td{overflow-wrap:anywhere}h2{margin-top:28px}.inventory-device{border-top:2px solid #18212b;margin-top:32px;padding-top:12px}"
        ".inventory-device h3{margin-bottom:4px}.inventory-device h4{margin:20px 0 8px}"
        ".inventory-device td:first-child{width:38%;font-weight:600}tr{break-inside:avoid}h3,h4{break-after:avoid}"
        "@media print{.inventory-device{break-before:page}} </style><body>",
        "<h1>" + escape(name) + "</h1>",
        "<p>" + escape(report["client"]["name"]) + " · "
        + escape(report["generated_at"].isoformat()) + "</p>",
        "<p>Standorte: " + escape(", ".join(s["name"] for s in report["site_scope"])) + "</p>",
        f'<p>Patchinstallationen: letzte {config["patch_days"]} Tage. '
        "Status, Checks und Alarme zeigen den aktuellen Stand.</p>",
    ]
    topic = report.get("topic")
    if topic:
        parts.pop()  # Replace the patch-specific context with topic notes.
        parts += ["<p>" + escape(note) + "</p>" for note in topic["notes"]]
    summary = report["summary"]
    labels = {
        "total_agents": "Geräte", "online": "Online", "offline": "Offline",
        "overdue": "Überfällig", "patches_pending": "Freigegebene Patches offen",
        "patches_missing": "Weitere fehlende Patches",
        "patches_installed_recently": "Installierte Patches im Zeitfenster",
        "checks_failing": "Fehlgeschlagene Checks", "open_alerts": "Offene Alarme",
        "needs_reboot": "Neustarts erforderlich",
    }
    if "summary" in config["sections"]:
        parts += ["<h2>Übersicht</h2>", table(
            ["Kennzahl", "Anzahl"],
            [(m["label"], m["value"]) for m in topic["metrics"]] if topic else
            [(label, summary[key]) for key, label in labels.items()]
        )]
    if "recommendations" in config["sections"] and topic:
        parts.append("<h2>Handlungsbedarf</h2><ul>" + "".join(
            "<li>" + escape(a["title"]) + ": " + escape(a["text"]) + "</li>"
            for a in topic["actions"]
        ) + "</ul>")
    if "recommendations" in config["sections"] and not topic:
        actions = {
            "overdue": "Überfällige Geräte: Verbindung und Agent-Dienst prüfen.",
            "offline": "Offline-Geräte: geplante Abschaltungen abgleichen.",
            "checks_failing": "Fehlgeschlagene Checks untersuchen.",
            "open_alerts": "Offene Alarme bewerten und bearbeiten.",
            "patches_pending": "Freigegebene Patches im Wartungsfenster installieren.",
            "patches_missing": "Fehlende Patches und Freigaben bewerten.",
            "needs_reboot": "Neustarts mit Anwendern abstimmen.",
        }
        parts.append("<h2>Handlungsbedarf</h2><ul>" + "".join(
            f"<li>{escape(text)} ({summary[key]})</li>"
            for key, text in actions.items() if summary[key]
        ) + "</ul>")
    if "agents" in config["sections"] and topic:
        parts.append("<h2>" + escape(topic["table_title"]) + "</h2>")
        if topic.get("device_groups"):
            for device in topic["device_groups"]:
                parts += ['<article class="inventory-device"><h3>' + escape(device["name"]) + "</h3>",
                          "<p>Standort: " + escape(device["site"]) + "</p>"]
                start = device["row_start"]
                sections = {}
                for row in topic["rows"][start:start + device["row_count"]]:
                    sections.setdefault(row[2], []).append(row[3:])
                for section, entries in sections.items():
                    parts += ["<h4>" + escape(section) + "</h4>", table(["Merkmal", "Wert"], entries)]
                parts.append("</article>")
        else:
            parts.append(table(topic["headers"], topic["rows"]))
        if not topic["rows"]:
            parts.append("<p>" + escape(topic["empty_message"]) + "</p>")
    if "agents" in config["sections"] and not topic:
        agents = report["agents"]
        if config["template"] == "issues":
            agents = [a for a in agents if a["status"] in ("offline", "overdue")
                      or a["checks"]["failing"] or a["open_alerts"]]
        headers = ["Gerät", "Standort", "Status"]
        if config["template"] == "inventory":
            headers += ["Betriebssystem", "Gerätetyp"]
            rows = [(a["hostname"], a["site"], a["status"], a["operating_system"],
                     a["monitoring_type"]) for a in agents]
        else:
            headers += ["Patches offen", "Weitere fehlend", "Installiert",
                        "Checks fehlgeschlagen", "Alarme", "Neustart"]
            rows = [(a["hostname"], a["site"], a["status"], a["patches"]["pending"],
                     a["patches"]["missing"], a["patches"]["installed_recently"],
                     a["checks"]["failing"], a["open_alerts"],
                     "Ja" if a["needs_reboot"] else "Nein") for a in agents]
        parts += ["<h2>Geräte</h2>", table(headers, rows)]
    if "alerts" in config["sections"]:
        parts += ["<h2>Offene Alarme</h2>", table(
            ["Gerät", "Schweregrad", "Meldung", "Zeit"],
            [(a["hostname"], a["severity"], a["message"], a["alert_time"])
             for a in report["alerts"]],
        )]
        if report["alerts_truncated"]:
            parts.append("<p>Nur die neuesten 500 Alarme sind aufgeführt.</p>")
    return "".join(parts) + "</body></html>"


@app.task
def send_due_reports():
    now = timezone.now()
    ids = ReportDelivery.objects.filter(enabled=True, next_run_at__lte=now).values_list("pk", flat=True)
    for pk in ids.iterator():
        with transaction.atomic():
            delivery = ReportDelivery.objects.select_for_update(skip_locked=True).filter(
                pk=pk, enabled=True, next_run_at__lte=now
            ).first()
            if delivery is None:
                continue
            delivery.next_run_at = next_occurrence(vars(delivery), now)
            delivery.last_attempt_at = now
            delivery.last_status = "sending"
            delivery.last_error = ""
            delivery.save(update_fields=[
                "next_run_at", "last_attempt_at", "last_status", "last_error",
            ])
        # ponytail: claim is committed before SMTP. Do not retry an ambiguous SMTP result:
        # a worker crash may lose one delivery, but won't automatically duplicate it.
        try:
            owner = get_user_model().objects.select_related("role").get(pk=delivery.owner_id)
            report = delivery_report(owner, delivery.configuration, delivery.site_ids)
            _, ok = get_core_settings().send_mail(
                subject=f"QDT Reports: {delivery.name}",
                body="Der aktuelle Bericht ist als HTML-Datei beigefügt.",
                attachment=render_report(delivery.name, delivery.configuration, report),
                attachment_filename=f"qdt-report-{delivery.pk}",
                attachment_type="html",
                override_recipients=delivery.recipients,
            )
            status = "sent" if ok else "failed"
            error = "" if ok else "SMTP-Versand fehlgeschlagen. Serverprotokoll prüfen."
        except APIException:
            status, error = "blocked", "Bericht oder erforderliche Berechtigung nicht mehr verfügbar."
        except Exception:
            logger.exception("Scheduled report %s failed", pk)
            status, error = "failed", "Bericht konnte nicht versendet werden. Serverprotokoll prüfen."
        updates = {"last_status": status, "last_error": error}
        if status == "sent":
            updates["last_sent_at"] = timezone.now()
        ReportDelivery.objects.filter(pk=pk, last_attempt_at=now).update(**updates)
        if status in ("sent", "failed"):
            notify_matrix_channels(delivery, status, error)
