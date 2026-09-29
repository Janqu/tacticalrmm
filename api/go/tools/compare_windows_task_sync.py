"""Windows scheduler reconciliation with Django and an isolated NATS responder."""
import json
import os
import subprocess
from concurrent.futures import ThreadPoolExecutor
from contextlib import nullcontext
from datetime import datetime, timedelta, timezone
from unittest.mock import patch
from urllib.parse import urlparse

from nats_fixture import responder


def run(seed, binary, dsn, nats_url=None):
    from agents.models import Agent
    from alerts.models import Alert
    from automation.models import Policy
    from autotasks.models import AutomatedTask, TaskResult
    from core.tasks import sync_scheduled_tasks
    from django.core.cache import cache
    from django.db import connection

    assert urlparse(dsn).hostname in ("localhost", "127.0.0.1", "::1")
    with connection.cursor() as cursor:
        cursor.execute("SELECT current_schema()")
        schema = cursor.fetchone()[0]
        assert schema.startswith("go_contract_") and schema.replace("_", "").isalnum()
    # Django's async ORM runs on another thread/connection. Keep it in the same
    # isolated schema instead of inheriting the main connection's public default.
    database_options = patch.dict(connection.settings_dict["OPTIONS"], {"options": f"-c search_path={schema}"})
    database_options.start()
    broker = nats_url or os.environ["TRMM_TEST_NATS_URL"]
    now = datetime(2026, 9, 25, 12, 0, tzinfo=timezone.utc)
    count = 0
    subject = "windows-sync-contract-agent"

    def cleanup():
        Agent.objects.all().delete()
        Policy.objects.all().delete()
        AutomatedTask.objects.all().delete()

    def setup(kind="daily", state="initial", mode="normal"):
        cleanup()
        seed()
        Policy.objects.bulk_create([Policy(id=31, name="Windows sync", active=mode != "inactive")])
        Agent.objects.bulk_create([Agent(id=31, agent_id=subject, hostname="Sync", site_id=1,
                                        plat="windows", monitoring_type="server", version="2.6.0",
                                        last_seen=now, maintenance_mode=True, policy_id=31)])
        AutomatedTask.objects.bulk_create([AutomatedTask(
            id=31, name="Sync task", win_task_name="TacticalRMM_sync_fixture", policy_id=31,
            task_type=kind, enabled=False, task_supported_platforms=["windows"],
            run_time_date=None if mode == "missing-date" else now-timedelta(days=20, minutes=17),
            expire_date=now+timedelta(days=10, minutes=23),
            daily_interval=3, weekly_interval=2, run_time_bit_weekdays=65,
            monthly_days_of_month=2147483651, monthly_months_of_year=4095, monthly_weeks_of_month=17,
            random_task_delay="2h", task_repetition_interval="15m", task_repetition_duration="1d",
            stop_task_at_duration_end=True, remove_if_not_scheduled=True, run_asap_after_missed=True,
            task_instance_policy=0,
        )])
        if state != "missing":
            TaskResult.objects.bulk_create([TaskResult(task_id=31, agent_id=31, sync_status=state,
                stdout="preserved", retcode=9, status="failing", run_status="completed", last_run=now-timedelta(days=1))])
        if state == "pendingdeletion":
            AutomatedTask.objects.update(policy_id=None,agent_id=31)
            Alert.objects.bulk_create([Alert(id=31, agent_id=31, assigned_task_id=31, alert_type="task")])
        if mode == "old": Agent.objects.update(version="1.5.9")
        if mode == "old-onboarding": Agent.objects.update(version="2.6.0rc1")
        if mode == "offline": Agent.objects.update(last_seen=now-timedelta(days=1))
        if mode == "excluded": Policy.objects.get(pk=31).excluded_agents.add(31)
        if mode == "platform": AutomatedTask.objects.update(task_supported_platforms=["linux"])
        if mode == "direct": AutomatedTask.objects.update(policy_id=None, agent_id=31, task_supported_platforms=[])
        cache.clear()

    def state():
        return (list(TaskResult.objects.order_by("task_id", "agent_id").values("task_id", "agent_id", "sync_status", "stdout", "stderr", "retcode", "status", "run_status", "last_run", "locked_at", "execution_time")),
                list(AutomatedTask.objects.values_list("id", flat=True)), list(Alert.objects.values_list("id", flat=True)))

    def command(dry=False):
        args = [str(binary), "--job", "sync-windows-tasks", "--now", now.isoformat()] + (["--dry-run"] if dry else [])
        result = subprocess.run(args, env=os.environ | {"DATABASE_URL": dsn, "NATS_URL": broker,
            "NATS_USER": "tacticalrmm", "NATS_PASSWORD": "trmm-test-only"}, capture_output=True, text=True, timeout=45)
        return result.returncode, json.loads(result.stdout) if result.stdout else None, result.stderr

    scenarios = [(kind, "missing", "normal", "ok") for kind in
                 ("manual", "checkfailure", "runonce", "daily", "weekly", "monthly", "monthlydow", "onboarding")]
    scenarios += [("daily", status, mode, reply) for status, mode, reply in [
        ("initial", "missing-date", "ok"), ("notsynced", "normal", "ok"), ("initial", "normal", "denied"),
        ("notsynced", "normal", "denied"), ("pendingdeletion", "normal", "ok"),
        ("pendingdeletion", "normal", "The system cannot find the file specified"),
        ("pendingdeletion", "normal", "denied"), ("synced", "normal", "ok"),
        ("initial", "old", "ok"), ("initial", "offline", "ok"), ("initial", "inactive", "ok"),
        ("initial", "excluded", "ok"), ("initial", "platform", "ok"), ("initial", "direct", "ok"),
    ]]
    scenarios.append(("onboarding", "initial", "old-onboarding", "ok"))
    try:
        for kind, status, mode, reply in scenarios:
            setup(kind, status, mode)
            with responder(subject, [reply]) as peer:
                with patch("core.tasks.redis_lock", return_value=nullcontext(True)), \
                     patch("core.tasks.setup_nats_options", return_value={"servers": [broker], "user": "tacticalrmm", "password": "trmm-test-only"}), \
                     patch("django.utils.timezone.now", return_value=now):
                    sync_scheduled_tasks()
                expected, messages = state(), list(peer.messages)
            setup(kind, status, mode)
            before = state()
            with responder(subject, [reply]) as peer:
                code, stats, error = command(dry=True)
                assert code == 0 and state() == before and not peer.messages and stats["eligible"] == len(messages), (kind,status,mode,stats,error)
                code, stats, error = command()
                assert code == 0 and state() == expected and peer.messages == messages, (kind,status,mode,stats,error,expected,state(),messages,peer.messages)
            count += 1

        # A wire error may arrive after installation/onboarding: never replay it.
        setup("onboarding", "missing")
        with responder(subject, [b"\xc1"]) as peer:
            code, stats, error = command()
            assert code == 0 and stats["uncertain"] == 1 and len(peer.messages) == 1, (stats,error)
            assert TaskResult.objects.get().sync_status == "syncuncertain"
            code, stats, error = command()
            assert code == 0 and stats["eligible"] == 0 and len(peer.messages) == 1, (stats,error)
        count += 1

        setup("onboarding", "missing")
        with responder(subject, ["ok"]) as peer:
            with ThreadPoolExecutor(max_workers=2) as executor:
                results = list(executor.map(lambda _: command(), range(2)))
            assert all(row[0] == 0 for row in results) and len(peer.messages) == 1, (results,peer.messages)
        count += 1

        # The responder checks committed state from a separate DB connection,
        # then models a newer Django config write while the old command is in flight.
        setup()
        def supersede(_payload):
            import psycopg
            with psycopg.connect(dsn.split("?", 1)[0], options=f"-c search_path={schema}") as db, db.cursor() as cursor:
                cursor.execute("SELECT sync_status FROM autotasks_taskresult WHERE agent_id=31 AND task_id=31")
                assert cursor.fetchone() == ("syncing",)
                cursor.execute("UPDATE autotasks_taskresult SET sync_status='notsynced' WHERE agent_id=31 AND task_id=31")
            return "ok"
        with responder(subject, [supersede]) as peer:
            code, stats, error = command()
            assert code == 0 and stats["superseded"] == 1 and TaskResult.objects.get().sync_status == "notsynced", (stats,error)
        count += 1

        for change_task in (False, True):
            setup("onboarding")
            def ambiguous_edit(payload):
                supersede(payload)
                if change_task:
                    import psycopg
                    with psycopg.connect(dsn.split("?", 1)[0], options=f"-c search_path={schema}") as db, db.cursor() as cursor:
                        cursor.execute("UPDATE autotasks_automatedtask SET name='New config' WHERE id=31")
                return b"\xc1"
            with responder(subject, [ambiguous_edit]) as peer:
                code, stats, error = command()
                assert code == 0 and stats["uncertain"] == 1 and TaskResult.objects.get().sync_status == "syncuncertain", (stats,error)
                assert command()[1]["eligible"] == 0 and len(peer.messages) == 1
                # A later ordinary config edit cannot erase durable ambiguity.
                AutomatedTask.objects.update(name="Edited after lost reply")
                TaskResult.objects.update(sync_status="notsynced")
                blocked_stats = command()[1]
                assert blocked_stats["eligible"] == 0 and blocked_stats["uncertain"] == 1 and len(peer.messages) == 1
            count += 1

        setup(state="pendingdeletion")
        AutomatedTask.objects.update(policy_id=31,agent_id=None)
        before = state()
        with responder(subject, ["ok"]) as peer:
            code, stats, error = command()
            assert code == 0 and stats["unsupported"] == 1 and not peer.messages and state()==before, (stats,error)
        count += 1

        for phase in ("claim", "completion"):
            setup("onboarding", "missing")
            table = "qdt_windows_task_sync_claim" if phase=="claim" else "autotasks_taskresult"
            expression = "agent_id <> 31" if phase=="claim" else "sync_status <> 'synced'"
            with connection.cursor() as cursor:
                cursor.execute(f"ALTER TABLE {table} ADD CONSTRAINT reject_sync_test CHECK ({expression}) NOT VALID")
            try:
                with responder(subject, ["ok"]) as peer:
                    code, _, _ = command()
                    assert code != 0 and len(peer.messages)==(0 if phase=="claim" else 1)
                    with connection.cursor() as cursor:
                        cursor.execute("SELECT count(*) FROM qdt_windows_task_sync_claim")
                        assert cursor.fetchone()[0]==(0 if phase=="claim" else 1)
                    if phase=="claim":
                        assert not TaskResult.objects.exists()
                    else:
                        assert command()[1]["eligible"]==0 and len(peer.messages)==1
            finally:
                with connection.cursor() as cursor:
                    cursor.execute(f"ALTER TABLE {table} DROP CONSTRAINT reject_sync_test")
            count += 1
        print(f"Windows task sync: {count} Django/NATS/claim contracts passed")
        return count
    finally:
        database_options.stop()
        cleanup()
        seed()
