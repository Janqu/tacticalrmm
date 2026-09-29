"""Real Django state comparisons for explicit native housekeeping jobs."""
import json
import os
import subprocess
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone
from unittest.mock import patch
from urllib.parse import urlparse


def run(seed, binary, dsn):
    from agents.models import Agent, AgentHistory
    from agents.tasks import prune_agent_history
    from alerts.models import Alert
    from alerts.tasks import unsnooze_alerts
    from django.db import connection

    assert urlparse(dsn).hostname in ("localhost", "127.0.0.1", "::1")
    with connection.cursor() as cursor:
        cursor.execute("SELECT current_schema()")
        schema = cursor.fetchone()[0]
        assert schema.startswith("go_contract_")
    now = datetime(2026, 9, 25, 12, 0, tzinfo=timezone.utc)
    count = 0

    def setup():
        AgentHistory.objects.all().delete()
        Alert.objects.all().delete()
        Agent.objects.all().delete()
        seed()
        Agent.objects.bulk_create([Agent(id=51, agent_id="housekeeping", hostname="fixture", site_id=1)])
        for i, (snoozed, offset) in enumerate(((True, -1), (True, 0), (True, 1), (True, None), (False, -1)), 51):
            Alert.objects.bulk_create([Alert(id=i, agent_id=51, snoozed=snoozed,
                snooze_until=now+timedelta(microseconds=offset) if offset is not None else None)])
        for i, offset in enumerate((-1, 0, 1), 51):
            AgentHistory.objects.bulk_create([AgentHistory(id=i, agent_id=51, command="keep payload")])
            AgentHistory.objects.filter(pk=i).update(time=now-timedelta(days=30)+timedelta(microseconds=offset))

    def state():
        return (list(Alert.objects.order_by("id").values()), list(AgentHistory.objects.order_by("id").values()))

    def command(job, *args):
        result = subprocess.run([str(binary), "--job", job, "--now", now.isoformat(), *args],
            env=os.environ | {"DATABASE_URL": dsn}, capture_output=True, text=True, timeout=40)
        return result.returncode, json.loads(result.stdout) if result.stdout else None, result.stderr

    try:
        for job, task, args, eligible in (("unsnooze-alerts", unsnooze_alerts, [], 2),
                ("prune-agent-history", lambda: prune_agent_history(30), ["--older-than-days", "30"], 1)):
            setup()
            before = state()
            with patch("django.utils.timezone.now", return_value=now):
                task()
            expected = state()
            # Restore the original rows, retaining their automatically assigned timestamps.
            if job == "unsnooze-alerts":
                for row in before[0]:
                    Alert.objects.filter(pk=row["id"]).update(snoozed=row["snoozed"], snooze_until=row["snooze_until"])
            else:
                for row in before[1]:
                    if not AgentHistory.objects.filter(pk=row["id"]).exists():
                        AgentHistory.objects.bulk_create([AgentHistory(**row)])
                        AgentHistory.objects.filter(pk=row["id"]).update(time=row["time"])
            code, report, error = command(job, *args, "--dry-run")
            assert code==0 and report["eligible"]==eligible and report["updated"]==0 and state()==before, (report, error)
            count += 1
            code, report, error = command(job, *args)
            assert code==0 and report["updated"]==eligible and state()==expected, (report, error)
            count += 1
            assert command(job, *args)[1]["updated"]==0 and state()==expected
            count += 1
            setup()
            with ThreadPoolExecutor(max_workers=2) as executor:
                results = list(executor.map(lambda _: command(job, *args), range(2)))
            assert all(r[0]==0 for r in results) and sum(r[1]["updated"] for r in results)==eligible, results
            count += 1

        setup()
        before = state()
        for args in ([], ["--older-than-days", "-1"], ["--older-than-days", "3652059"], ["--older-than-days", "1000000"]):
            assert command("prune-agent-history", *args)[0]!=0 and state()==before
            count += 1
        # Zero retention is explicitly allowed; all fixture history is in the past.
        code, report, error = command("prune-agent-history", "--older-than-days", "0")
        assert code==0 and report["updated"]==3 and not AgentHistory.objects.exists(), (report, error)
        count += 1
        from alerts.models import MatrixChannel, MatrixDelivery
        from alerts.tasks import prune_resolved_alerts
        from django.db import transaction
        from qdt_snmp.models import SnmpDevice, SnmpAlert

        def setup_alerts():
            setup()
            SnmpDevice.objects.all().delete()
            MatrixChannel.objects.all().delete()
            MatrixChannel.objects.bulk_create([MatrixChannel(id=51, name="fixture", enabled=False,
                homeserver="https://invalid.example", room_id="!fixture:test", token_key="fixture")])
            SnmpDevice.objects.bulk_create([SnmpDevice(id=51, site_id=1, name="fixture", ip="192.0.2.1")])
            for i, (resolved, offset) in enumerate(((True, -1), (True, 0), (True, 1), (True, None), (False, -1)), 51):
                Alert.objects.filter(pk=i).update(resolved=resolved,
                    alert_time=now-timedelta(days=30)+timedelta(microseconds=offset) if offset is not None else None,
                    resolved_on=now)
                MatrixDelivery.objects.bulk_create([MatrixDelivery(id=i, channel_id=51, alert_id=i, event="resolved", body="fixture")])
                SnmpAlert.objects.bulk_create([SnmpAlert(id=i, device_id=51, metric=f"metric-{i}", severity="error", alert_id=i)])
                with connection.cursor() as cursor:
                    cursor.execute("INSERT INTO qdt_email_delivery_queue(alert_id,recovery) VALUES(%s,true)", [i])
                    cursor.execute("INSERT INTO qdt_matrix_delivery_queue(delivery_id,homeserver,room_id,token_key) VALUES(%s,'https://invalid.example','!fixture:test','fixture')", [i])

        def alert_state():
            queues = []
            with connection.cursor() as cursor:
                for table, key in (("qdt_email_delivery_queue", "alert_id"), ("qdt_matrix_delivery_queue", "delivery_id")):
                    cursor.execute(f"SELECT * FROM {table} ORDER BY {key}")
                    queues.append(cursor.fetchall())
            return (state(), list(MatrixDelivery.objects.order_by("id").values()),
                    list(SnmpAlert.objects.order_by("id").values()), queues)

        setup_alerts()
        before = alert_state()
        with transaction.atomic():
            with patch("django.utils.timezone.now", return_value=now):
                prune_resolved_alerts(30)
            expected = alert_state()
            transaction.set_rollback(True)
        job, args = "prune-resolved-alerts", ["--older-than-days", "30"]
        code, report, error = command(job, *args, "--dry-run")
        assert code==0 and report["eligible"]==1 and report["updated"]==0 and alert_state()==before, (report, error)
        count += 1
        code, report, error = command(job, *args)
        assert code==0 and report["updated"]==1 and alert_state()==expected, (report, error)
        count += 1
        assert command(job, *args)[1]["updated"]==0 and alert_state()==expected
        count += 1
        setup_alerts()
        with ThreadPoolExecutor(max_workers=2) as executor:
            results = list(executor.map(lambda _: command(job, *args), range(2)))
        assert all(r[0]==0 for r in results) and sum(r[1]["updated"] for r in results)==1, results
        count += 1
        setup_alerts()
        before = alert_state()
        for invalid in ([], ["--older-than-days", "-1"], ["--older-than-days", "3652059"], ["--older-than-days", "1000000"]):
            assert command(job, *invalid)[0]!=0 and alert_state()==before
            count += 1
        # Failure at transaction commit must restore children and detached links too.
        with connection.cursor() as cursor:
            cursor.execute("CREATE TABLE retain_alert (alert_id integer REFERENCES alerts_alert(id) DEFERRABLE INITIALLY DEFERRED)")
            cursor.execute("INSERT INTO retain_alert VALUES(51)")
        try:
            assert command(job, *args)[0]!=0 and alert_state()==before
        finally:
            with connection.cursor() as cursor:
                cursor.execute("DROP TABLE retain_alert")
        count += 1
        import psycopg
        with psycopg.connect(**connection.get_connection_params()) as blocker:
            with blocker.cursor() as cursor:
                cursor.execute("SELECT set_config('search_path', %s, false)", [schema])
                cursor.execute("SELECT id FROM alerts_alert WHERE id=51 FOR UPDATE")
                code, report, error = command(job, *args)
                assert code==0 and report["updated"]==0 and alert_state()==before, (report, error)
        assert command(job, *args)[1]["updated"]==1
        count += 1
        # Cross the 1000-ID chunk boundary without exceeding PostgreSQL parameter limits.
        setup_alerts()
        Alert.objects.bulk_create([Alert(id=i, resolved=True, hidden=True) for i in range(1000, 2001)])
        Alert.objects.filter(id__gte=1000).update(alert_time=now-timedelta(days=31))
        code, report, error = command(job, *args)
        assert code==0 and report["updated"]==1002 and Alert.objects.count()==4, (report, error)
        count += 1
        SnmpDevice.objects.all().delete()
        MatrixChannel.objects.all().delete()
        print(f"Housekeeping: {count} Django/state/concurrency contracts passed")
    finally:
        AgentHistory.objects.all().delete()
        Alert.objects.all().delete()
        Agent.objects.all().delete()
        seed()
