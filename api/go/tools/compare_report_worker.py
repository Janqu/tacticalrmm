"""Django/Go scheduled report state and real loopback SMTP comparisons."""
import json
import os
import subprocess
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, time, timedelta, timezone
from unittest.mock import patch
from urllib.parse import urlparse

from smtp_fixture import smtp_inbox


def run(seed, binary, dsn):
    from accounts.models import Role, User
    from agents.models import Agent
    from alerts.models import Alert, MatrixChannel
    from clients.models import Site
    from core.models import CoreSettings, GlobalKVStore
    from django.core.cache import cache
    from django.db import connection
    from qdt_reports.models import ReportDelivery
    from qdt_reports.serializers import ConfigurationOptionsSerializer
    from qdt_reports.tasks import send_due_reports
    from qdt_snmp.models import SnmpDevice

    assert urlparse(dsn).hostname in ("localhost", "127.0.0.1", "::1")
    with connection.cursor() as cursor:
        cursor.execute("SELECT current_schema()")
        schema = cursor.fetchone()[0]
    assert schema.startswith("go_contract_")
    now = datetime(2026, 9, 25, 12, 0, 0, 123400, tzinfo=timezone.utc)
    count = 0

    def command(dry=False):
        args = [str(binary), "--job", "send-due-reports", "--now", now.isoformat()]
        if dry:
            args.append("--dry-run")
        result = subprocess.run(args, env=os.environ | {"DATABASE_URL": dsn}, capture_output=True, text=True, timeout=40)
        return result.returncode, json.loads(result.stdout) if result.stdout else None, result.stderr

    def setup(port, template="health", mode="send"):
        ReportDelivery.objects.all().delete()
        SnmpDevice.objects.all().delete()
        Agent.objects.all().delete()
        MatrixChannel.objects.all().delete()
        seed()
        Site.objects.bulk_create([Site(id=2, name="Second site", client_id=1)])
        Role.objects.filter(pk=1).update(can_manage_reports=True, can_view_reports=False)
        Agent.objects.bulk_create([Agent(id=51, agent_id="report-worker-agent", hostname="<Host>", site_id=1,
                                        last_seen=now, total_ram=4, needs_reboot=True, plat="linux",
                                        disks=[{"device": "/", "percent": 98}], wmi_detail={"cpus": ["CPU"]})])
        Alert.objects.bulk_create([Alert(id=51, agent_id=51, alert_type="custom", severity="warning", message="<test>")])
        Alert.objects.filter(pk=51).update(alert_time=now)
        SnmpDevice.objects.bulk_create([SnmpDevice(id=51, site_id=1, name="Printer", ip="192.0.2.51", device_type="printer")])
        CoreSettings.objects.update(smtp_host="127.0.0.1", smtp_port=port, smtp_requires_auth=False,
                                    smtp_from_email="sender@example.com", smtp_from_name="Büro", email_alert_recipients=["wrong@example.com"])
        config = ConfigurationOptionsSerializer(data={"template": template, "client_id": 1,
                "sections": ["summary", "recommendations", "agents", "alerts"]})
        config.is_valid(raise_exception=True)
        ReportDelivery.objects.bulk_create([ReportDelivery(id=51, owner_id=2, name="<Weekly & report>",
            configuration=dict(config.validated_data), site_ids=[1, 2], recipients=["report@example.com"],
            enabled=mode!="disabled", frequency="daily", run_time=time(8, 30), timezone="Europe/Berlin",
            next_run_at=now-timedelta(days=5) if mode!="future" else now+timedelta(days=1))])
        if mode == "inactive":
            User.objects.filter(pk=2).update(is_active=False)
        elif mode == "installer":
            User.objects.filter(pk=2).update(is_installer_user=True)
        elif mode == "permission":
            Role.objects.filter(pk=1).update(can_manage_reports=False, can_view_reports=True)
        elif mode == "scope":
            Role.objects.get(pk=1).can_view_clients.clear()
        elif mode == "client":
            value = dict(config.validated_data)
            value["client_id"] = 999
            ReportDelivery.objects.filter(pk=51).update(configuration=value)
        elif mode == "smtp":
            CoreSettings.objects.update(smtp_host="")
        elif mode == "matrix-failure":
            MatrixChannel.objects.bulk_create([MatrixChannel(id=51, name="Report", enabled=True, homeserver="https://invalid.example", room_id="!report:example", token_key="absent")])
            ReportDelivery.objects.get(pk=51).matrix_channels.add(51)
        cache.clear()

    def state():
        value = ReportDelivery.objects.values().get(pk=51)
        if value["last_sent_at"] is not None:
            value["last_sent_at"] = "sent timestamp"
        return value

    def message_value(message):
        return {"subject": str(message["Subject"]), "from": str(message["From"]), "to": str(message["To"]),
                "parts": [(part.get_content_type(), part.get_filename(), part.get_content().replace("\r\n", "\n"))
                          for part in message.walk() if not part.is_multipart()]}

    with smtp_inbox() as (port, inbox):
        try:
            cases = [(template, "send") for template in ("health", "patches", "issues", "software", "low_ram", "low_disk", "reboots", "offline", "printers", "inventory")]
            cases += [("health", mode) for mode in ("disabled", "future", "inactive", "installer", "permission", "scope", "client", "smtp", "matrix-failure")]
            for template, mode in cases:
                setup(port, template, mode)
                with patch("django.utils.timezone.now", return_value=now), patch("qdt_reports.tasks.notify_matrix_channels"):
                    send_due_reports()
                expected = state()
                expected_message = message_value(inbox.get(timeout=2)) if expected["last_status"] == "sent" else None
                setup(port, template, mode)
                code, stats, error = command()
                assert code == 0, (template, mode, error)
                assert state() == expected, (template, mode, expected, state())
                actual_message = message_value(inbox.get(timeout=2)) if stats["sent"] else None
                assert actual_message == expected_message, (template, mode, expected_message, actual_message)
                assert inbox.empty(), "duplicate SMTP delivery"
                before = state()
                code, repeated, error = command()
                assert code == 0 and repeated["claimed"] == 0 and state() == before and inbox.empty(), (repeated, error)
                count += 1

            setup(port)
            before = state()
            code, stats, error = command(dry=True)
            assert code == 0 and stats["due"] == 1 and stats["claimed"] == 0 and state() == before and inbox.empty(), (stats, error)
            count += 1

            # Concurrent processes must commit only one claim/send for this occurrence.
            setup(port)
            with ThreadPoolExecutor(max_workers=2) as executor:
                results = list(executor.map(lambda _: command(), range(2)))
            assert all(result[0] == 0 for result in results), results
            assert sum(result[1]["sent"] for result in results) == 1, results
            inbox.get(timeout=2)
            assert inbox.empty()
            count += 1

            # A committed sending state (e.g. a crashed process) is not retried.
            setup(port)
            ReportDelivery.objects.filter(pk=51).update(next_run_at=now+timedelta(days=1), last_status="sending", last_attempt_at=now)
            before = state()
            code, stats, error = command()
            assert code == 0 and stats["claimed"] == 0 and state() == before and inbox.empty()
            count += 1

            # A failed claim must roll back before SMTP, including the next run.
            setup(port)
            before = state()
            with connection.cursor() as cursor:
                cursor.execute("ALTER TABLE qdt_reports_reportdelivery ADD CONSTRAINT reject_sending CHECK (last_status <> 'sending') NOT VALID")
            try:
                code, _, _ = command()
                assert code != 0 and state() == before and inbox.empty()
            finally:
                with connection.cursor() as cursor:
                    cursor.execute("ALTER TABLE qdt_reports_reportdelivery DROP CONSTRAINT reject_sending")
            count += 1

            # Locked schedules are skipped, not waited on or double-claimed.
            import psycopg
            setup(port)
            before = state()
            with psycopg.connect(**connection.get_connection_params()) as blocker:
                with blocker.cursor() as cursor:
                    cursor.execute("SELECT set_config('search_path', %s, false)", [schema])
                    cursor.execute("SELECT id FROM qdt_reports_reportdelivery WHERE id=51 FOR UPDATE")
                    code, stats, error = command()
                    assert code == 0 and stats["skipped"] == 1 and state() == before and inbox.empty(), (stats, error)
            count += 1
            # Rejected/ambiguous SMTP DATA never marks sent and never retries.
            with smtp_inbox(accept=False) as (reject_port, rejected):
                setup(reject_port)
                code, stats, error = command()
                assert code == 0 and stats["failed"] == 1 and state()["last_sent_at"] is None, (stats, error)
                rejected.get(timeout=2)
                code, stats, error = command()
                assert code == 0 and stats["claimed"] == 0 and rejected.empty(), (stats, error)
            count += 1

            setup(port, mode="matrix-failure")
            GlobalKVStore.objects.bulk_create([GlobalKVStore(name="absent", value="test-token")])
            try:
                result = subprocess.run(["go", "test", "-race", "./internal/httpapi", "-run", "^TestReportWorkerCommitAndMatrix$", "-count=1"],
                                        env=os.environ | {"TRMM_REPORT_WORKER_TEST_DSN": dsn}, capture_output=True, text=True, timeout=90)
                assert result.returncode == 0, (result.stdout, result.stderr)
            finally:
                GlobalKVStore.objects.filter(name="absent").delete()
            count += 1
            print(f"Scheduled reports: {count} Django/SMTP/claim contracts passed")
        finally:
            ReportDelivery.objects.all().delete()
            SnmpDevice.objects.all().delete()
            Agent.objects.all().delete()
            MatrixChannel.objects.all().delete()
            seed()
