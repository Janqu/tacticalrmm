"""Differential contracts for the remaining Celery beat jobs moved to scheduled-jobs:
install-scheduled-win-updates, agent-auto-update, resolve-alerts, cache-db-fields
and core-maintenance. Real Django tasks run against the same isolated schema; agent
messaging is captured (Django) or received through the loopback test broker (Go)."""
import json
import os
import subprocess
import time
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack, nullcontext
from datetime import datetime, timedelta, timezone
from types import SimpleNamespace
from unittest.mock import patch
from urllib.parse import urlparse


def run(seed, binary, dsn, redis_url, nats_url):
    from agents.models import Agent, AgentHistory
    from alerts.models import Alert
    from automation.models import Policy
    from autotasks.models import AutomatedTask, TaskResult
    from checks.models import Check, CheckHistory, CheckResult
    from clients.models import Client, Site
    from core.models import CoreSettings
    from django.conf import settings
    from django.db import connection
    from logs.models import AuditLog, DebugLog, PendingAction
    from winupdate.models import WinUpdate, WinUpdatePolicy
    from nats_fixture import responder

    assert urlparse(dsn).hostname in ("localhost", "127.0.0.1", "::1")
    assert urlparse(redis_url).hostname in ("localhost", "127.0.0.1", "::1")
    with connection.cursor() as cursor:
        cursor.execute("SELECT current_schema()")
        assert cursor.fetchone()[0].startswith("go_contract_")
    count = 0

    def command(job, now, *args, extra=None):
        env = os.environ | {"DATABASE_URL": dsn, "QDT_EMAIL_DELIVERIES_ENABLED": "false", "QDT_MATRIX_DELIVERIES_ENABLED": "false",
                            "DJANGO_CACHE_REDIS_URL": redis_url, "LATEST_AGENT_VER": settings.LATEST_AGENT_VER,
                            "AGENT_ARTIFACT_BASE_URL": "https://artifacts.example.test/agents"} | (extra or {})
        if nats_url and "--dry-run" not in args:
            env |= {"NATS_URL": nats_url, "NATS_USER": "tacticalrmm", "NATS_PASSWORD": "trmm-test-only"}
        result = subprocess.run([str(binary), "--job", job, "--now", now.isoformat(), "--scan-pause", "0s", *args],
                                env=env, capture_output=True, text=True, timeout=60)
        return result.returncode, json.loads(result.stdout.splitlines()[0]) if result.stdout else None, result.stderr

    def reset():
        for model in (PendingAction, DebugLog, AuditLog, CheckHistory, AgentHistory, Alert, WinUpdate, WinUpdatePolicy,
                      TaskResult, AutomatedTask, CheckResult, Check, Agent, Policy):
            model.objects.all().delete()
        with connection.cursor() as cursor:
            cursor.execute("DELETE FROM reporting_reporthistory")
            cursor.execute("DELETE FROM reporting_reporttemplate")
        seed()

    def agent(pk, **kw):
        fields = dict(id=pk, agent_id=f"sched-maint-{pk}", hostname=f"host-{pk}", site_id=1, plat="windows", goarch="amd64",
                      version="2.0.0", offline_time=4, overdue_time=30, monitoring_type="server")
        fields.update(kw)
        Agent.objects.bulk_create([Agent(**fields)])

    def capture_django():
        calls = []

        async def fake(self, data, timeout=30, wait=True):
            calls.append((self.agent_id, data))
        return calls, patch.object(Agent, "nats_cmd", fake)

    def go_publish(job, now, subjects, *args, extra=None):
        """Run the Go job with a responder on every subject; return (code, report, messages)."""
        if not nats_url:
            raise AssertionError("publish contracts require --nats-url")
        with ExitStack() as stack:
            peers = {s: stack.enter_context(responder(s, [None])) for s in subjects}
            code, report, error = command(job, now, *args, extra=extra)
            assert code == 0, error
            deadline = time.time() + 5
            while time.time() < deadline and sum(len(p.messages) for p in peers.values()) < report["published"]:
                time.sleep(0.05)
            return report, sorted((s, json.dumps(m, sort_keys=True)) for s, p in peers.items() for m in p.messages)

    # ---------------------------------------------------------------- install-scheduled-win-updates
    from winupdate.tasks import check_agent_update_schedule_task

    def win_state():
        return (list(Agent.objects.order_by("id").values_list("id", "patches_last_installed")),
                list(WinUpdate.objects.order_by("agent_id", "kb").values_list("agent_id", "kb", "guid", "action", "installed")),
                list(WinUpdatePolicy.objects.order_by("id").values("agent_id", "policy_id", "run_time_frequency", "run_time_hour", "run_time_days", "run_time_day")),
                list(DebugLog.objects.order_by("id").values_list("agent_id", "log_level", "log_type", "message", "entry_time")))

    def win_setup(rows, default_tz="Europe/Berlin"):
        reset()
        CoreSettings.objects.update(default_time_zone=default_tz, agent_debug_level="info")
        for row in rows:
            pk = row["id"]
            agent(pk, plat=row.get("plat", "windows"), version=row.get("version", "2.0.0"), last_seen=row.get("last_seen", row["now"]),
                  time_zone=row.get("tz"), patches_last_installed=row.get("last"))
            if row.get("policy"):
                p = dict(critical="inherit", important="inherit", moderate="inherit", low="inherit", other="inherit",
                         run_time_hour=3, run_time_frequency="daily", run_time_days=[], run_time_day=1)
                p.update(row["policy"])
                WinUpdatePolicy.objects.bulk_create([WinUpdatePolicy(agent_id=pk, **p)])
            for i, (guid, action, installed) in enumerate(row.get("updates", [(f"g{pk}", "approve", False)])):
                WinUpdate.objects.bulk_create([WinUpdate(agent_id=pk, guid=guid, kb=f"KB{pk}{i}", title=f"U{i}", action=action, installed=installed)])

    def win_compare(rows, now, default_tz="Europe/Berlin"):
        nonlocal count

        class FakeDT(datetime):
            @classmethod
            def now(cls, tz=None):
                return now.astimezone(tz)
        rows = [r | {"now": now} for r in rows]
        win_setup(rows, default_tz)
        calls, nats = capture_django()
        with nats, patch("django.utils.timezone.now", return_value=now), patch("winupdate.tasks.dt", SimpleNamespace(datetime=FakeDT)):
            check_agent_update_schedule_task()
        expected = win_state()
        expected_msgs = sorted((a, json.dumps(d, sort_keys=True)) for a, d in calls)
        win_setup(rows, default_tz)
        before = win_state()
        code, report, error = command("install-scheduled-win-updates", now, "--dry-run")
        assert code == 0 and report["due"] == len(calls) and win_state() == before, (report, error)
        report, msgs = go_publish("install-scheduled-win-updates", now, [f"sched-maint-{r['id']}" for r in rows])
        assert msgs == expected_msgs, (msgs, expected_msgs)
        assert win_state() == expected, (win_state(), expected)
        # Immediate rerun (same window / crash after claim): nothing is replayed.
        report, msgs = go_publish("install-scheduled-win-updates", now, [f"sched-maint-{r['id']}" for r in rows])
        assert report["published"] == 0 and msgs == [], report
        count += 3
        return len(calls)

    sunday_cest = datetime(2026, 10, 25, 0, 5, tzinfo=timezone.utc)   # 02:05 CEST, before the fold
    daily = {"run_time_frequency": "daily", "run_time_hour": 2, "run_time_days": [6]}
    base_rows = [
        {"id": 31, "policy": daily, "updates": [("a", "approve", False), (None, "approve", False), ("b", "approve", True), ("c", "ignore", False)]},
        {"id": 32, "policy": daily, "plat": "linux"},
        {"id": 33, "policy": daily, "last_seen": sunday_cest - timedelta(hours=2)},
        {"id": 34, "policy": daily, "version": "1.2.9"},
        {"id": 35, "policy": daily, "updates": []},
        {"id": 36},                                                     # no policy row: created, never due
        {"id": 37, "policy": daily, "tz": "America/New_York"},         # agent zone overrides default
        {"id": 38, "policy": daily, "last": sunday_cest - timedelta(hours=1)},          # same local day
        {"id": 39, "policy": daily, "last": datetime(2026, 10, 24, 21, 59, tzinfo=timezone.utc)},  # 23:59 previous local day
        {"id": 40, "policy": {"run_time_frequency": "inherit", "run_time_hour": 2, "run_time_days": [6]}},
        {"id": 41, "policy": daily, "updates": [("k", "approve", False)] * 1 + [("k2", "approve", False)]},
    ]
    assert win_compare(base_rows, sunday_cest) == 3
    # DST fold: 02:05 CET happens again an hour later; prior install suppresses it.
    win_compare([{"id": 31, "policy": daily, "last": sunday_cest}, {"id": 32, "policy": daily}], sunday_cest + timedelta(hours=1))
    # Monthly clamp quirk, 2026-03-30 03:05 CEST: days 29/30/31 all run, 28 does not.
    march = datetime(2026, 3, 30, 1, 5, tzinfo=timezone.utc)
    monthly = lambda d: {"run_time_frequency": "monthly", "run_time_hour": 3, "run_time_day": d}
    assert win_compare([{"id": 31 + i, "policy": monthly(d)} for i, d in enumerate((28, 29, 30, 31))], march) == 3
    # April has 30 days but is not clamped: day 31 never runs; day 30 does.
    april = datetime(2026, 4, 30, 1, 5, tzinfo=timezone.utc)
    assert win_compare([{"id": 31, "policy": monthly(31)}, {"id": 32, "policy": monthly(30)}], april) == 1
    # February (non-leap) clamps 29..31 to 28.
    feb = datetime(2026, 2, 28, 2, 5, tzinfo=timezone.utc)  # 03:05 CET
    assert win_compare([{"id": 31 + i, "policy": monthly(d)} for i, d in enumerate((28, 29, 31))], feb) == 3
    # Disabled setting and competing runners.
    win_setup([r | {"now": sunday_cest} for r in base_rows])
    before = win_state()
    code, report, error = command("install-scheduled-win-updates", sunday_cest, extra={"TRMM_DISABLE_WINUPDATES_INSTALL_TASK": "true"})
    assert code == 0 and report["disabled"] and win_state() == before, (report, error)
    with ExitStack() as stack:
        peers = [stack.enter_context(responder(f"sched-maint-{r['id']}", [None])) for r in base_rows]
        with ThreadPoolExecutor(max_workers=2) as pool:
            results = list(pool.map(lambda _: command("install-scheduled-win-updates", sunday_cest), range(2)))
        assert all(r[0] == 0 for r in results) and sum(r[1]["published"] for r in results) == 3, results
        time.sleep(0.5)
        assert sum(len(p.messages) for p in peers) == 3
    count += 2

    # ---------------------------------------------------------------- agent-auto-update
    from agents.tasks import auto_self_agent_update_task, send_agent_update_task
    latest = settings.LATEST_AGENT_VER
    now = datetime(2026, 10, 2, 12, 35, tzinfo=timezone.utc)

    def update_setup():
        reset()
        CoreSettings.objects.update(agent_auto_update=True, agent_debug_level="info")
        agent(51, version="2.0.0")
        agent(52, version="2.0.0", goarch=None)
        agent(53, version="1.3.0")
        agent(54, version=latest)
        agent(55, version="99.0.0")
        agent(56, version="2.0.0", plat="linux", goarch="arm64")
        PendingAction.objects.bulk_create([PendingAction(agent_id=51, action_type="agentupdate", status="pending", details={"old": 1}),
                                           PendingAction(agent_id=51, action_type="agentupdate", status="completed", details={}),
                                           PendingAction(agent_id=56, action_type="schedreboot", status="pending", details={})])
        PendingAction.objects.update(entry_time=now - timedelta(days=1))

    def update_state():
        # Artifact URLs intentionally differ (QDT artifacts vs upstream); compare the rest.
        rows = []
        for agent_id, action, status, details, entry in PendingAction.objects.order_by("agent_id", "status", "action_type").values_list("agent_id", "action_type", "status", "details", "entry_time"):
            details = dict(details or {})
            details.pop("url", None)
            if agent_id == 56 and action == "agentupdate":
                details.pop("inno", None)
            rows.append((agent_id, action, status, details, entry))
        return rows, list(DebugLog.objects.order_by("id").values_list("agent_id", "log_level", "log_type", "message"))

    update_setup()
    calls, nats = capture_django()
    with nats, patch("django.utils.timezone.now", return_value=now), \
            patch("agents.management.commands.update_agents.send_agent_update_task.delay", side_effect=lambda **kw: send_agent_update_task(**kw)):
        auto_self_agent_update_task()
    expected = update_state()
    expected_targets = sorted(a for a, _ in calls)
    update_setup()
    before = update_state()
    code, report, error = command("agent-auto-update", now, "--dry-run")
    assert code == 0 and report["due"] == len(calls) and update_state() == before, (report, error)
    report, msgs = go_publish("agent-auto-update", now, [f"sched-maint-{i}" for i in range(51, 57)])
    assert sorted(s for s, _ in msgs) == expected_targets and update_state() == expected, (msgs, calls, update_state(), expected)
    for subject, raw in msgs:
        payload = json.loads(raw)
        assert payload["func"] == "agentupdate" and payload["payload"]["version"] == latest, payload
    update_setup()
    code, report, error = command("agent-auto-update", now, extra={"TRMM_DISABLE_AGENT_AUTO_UPDATE_TASK": "1"})
    assert code == 0 and report["disabled"] and update_state() == before, (report, error)
    CoreSettings.objects.update(agent_auto_update=False)
    code, report, error = command("agent-auto-update", now)
    assert code == 0 and report["disabled"] and report["due"] == 0, (report, error)
    count += 4

    # ---------------------------------------------------------------- resolve-alerts
    from core.tasks import resolve_alerts_task
    from alerts.tasks import cache_agents_alert_template
    now = datetime(2026, 9, 25, 12, tzinfo=timezone.utc)

    def alert_setup(mode):
        reset()
        CoreSettings.objects.update(smtp_host="", alert_template_id=None)
        for i, minutes in enumerate((31, 10, 30, 5, None, 0), 61):
            agent(i, plat="linux", overdue_dashboard_alert=True, last_seen=now - timedelta(minutes=minutes) if minutes is not None else None,
                  maintenance_mode=(mode == "maintenance"), version="1.5.9" if mode == "legacy" else "2.0.0")
        if mode != "none":
            for i in range(61, 67):
                Alert.objects.bulk_create([Alert(id=i, agent_id=i, alert_type="availability", severity="error", hidden=False,
                                                 snoozed=True, snooze_until=now + timedelta(hours=1), message=f"existing {i}")])
            Alert.objects.update(alert_time=now - timedelta(days=1))
        cache_agents_alert_template()

    def alert_state():
        return list(Alert.objects.order_by("agent_id", "id").values("agent_id", "alert_type", "message", "severity", "hidden",
                                                                 "resolved", "resolved_on", "snoozed", "snooze_until"))

    for mode in ("none", "recovery", "maintenance", "legacy"):
        alert_setup(mode)
        with patch("core.tasks.redis_lock", return_value=nullcontext(True)), patch("django.utils.timezone.now", return_value=now):
            resolve_alerts_task()
        expected = alert_state()
        alert_setup(mode)
        before = alert_state()
        code, report, error = command("resolve-alerts", now, "--dry-run")
        assert code == 0 and alert_state() == before, (mode, report, error)
        code, report, error = command("resolve-alerts", now)
        assert code == 0 and report["created"] == 0 and alert_state() == expected, (mode, report, error, alert_state(), expected)
        count += 2

    # ---------------------------------------------------------------- cache-db-fields
    from core.tasks import cache_db_fields_task
    from django.core.cache import cache
    from django.core.cache.backends.redis import RedisCache
    shared = RedisCache(redis_url, {})
    now = datetime(2026, 10, 2, 12, tzinfo=timezone.utc)

    def cache_setup():
        reset()
        Client.objects.bulk_create([Client(id=71, name="cache client 71"), Client(id=72, name="cache client 72")])
        Site.objects.bulk_create([Site(id=71, name="s71", client_id=71), Site(id=72, name="s72", client_id=71),
                                  Site(id=73, name="s73", client_id=72), Site(id=74, name="empty", client_id=72)])
        Policy.objects.bulk_create([Policy(id=71, name="cache policy", active=True)])
        Site.objects.filter(pk=72).update(server_policy_id=71)
        seen = now
        agent(71, site_id=71, last_seen=seen)                                   # failing error check
        agent(72, site_id=71, last_seen=seen)                                   # warning check
        agent(73, site_id=72, last_seen=seen)                                   # failing policy check (warning severity)
        agent(74, site_id=72, last_seen=seen - timedelta(hours=1), overdue_email_alert=True)  # overdue
        agent(75, site_id=73, last_seen=seen, maintenance_mode=True)           # maintenance breaks first
        agent(76, site_id=73, last_seen=seen)                                   # failing task (error)
        agent(77, site_id=1, last_seen=seen, plat="linux")                     # failing policy task on other platform
        Check.objects.bulk_create([
            Check(id=71, agent_id=71, check_type="ping", ip="10.0.0.1", alert_severity="error"),
            Check(id=72, agent_id=72, check_type="cpuload", alert_severity="error"),
            Check(id=73, policy_id=71, check_type="ping", ip="10.0.0.9", alert_severity="warning"),
            Check(id=74, agent_id=73, check_type="memory", alert_severity="error"),
            Check(id=75, agent_id=76, check_type="ping", ip="10.0.0.2", alert_severity="info"),
        ])
        CheckResult.objects.bulk_create([
            CheckResult(agent_id=71, assigned_check_id=71, status="failing", alert_severity="warning"),
            CheckResult(agent_id=72, assigned_check_id=72, status="failing", alert_severity="warning"),
            CheckResult(agent_id=73, assigned_check_id=73, status="failing", alert_severity="error"),
            CheckResult(agent_id=73, assigned_check_id=74, status="passing", alert_severity="error"),
            CheckResult(agent_id=76, assigned_check_id=75, status="failing", alert_severity="error"),
        ])
        AutomatedTask.objects.bulk_create([
            AutomatedTask(id=71, agent_id=76, name="t", alert_severity="error", task_supported_platforms=["windows"]),
            AutomatedTask(id=72, policy_id=71, name="p", alert_severity="warning", task_supported_platforms=["windows"]),
            AutomatedTask(id=73, agent_id=77, name="l", alert_severity="info", task_supported_platforms=["linux"]),
        ])
        TaskResult.objects.bulk_create([TaskResult(agent_id=76, task_id=71, status="failing"),
                                        TaskResult(agent_id=73, task_id=72, status="failing"),
                                        TaskResult(agent_id=77, task_id=73, status="failing")])
        for i in range(71, 78):
            shared.delete(f"agent_checks_data_{i}")

    def cache_state(source):
        return (list(Site.objects.order_by("id").values_list("id", "failing_checks")),
                list(Client.objects.order_by("id").values_list("id", "failing_checks")),
                [source.get(f"agent_checks_data_{i}") for i in range(71, 78)])

    cache_setup()
    cache.clear()
    with patch("core.tasks.redis_lock", return_value=nullcontext(True)), patch("django.utils.timezone.now", return_value=now):
        cache_db_fields_task()
    expected = cache_state(cache)
    sites = dict(expected[0])
    assert sites[71] == {"error": True, "warning": False} and sites[72] == {"error": True, "warning": True} and sites[73] == {"error": False, "warning": False}, expected
    assert expected[2][2]["warning"] == 1 and expected[2][5]["info"] == 1 and all(v is not None for v in expected[2]), expected
    cache_setup()
    before = cache_state(shared)
    code, report, error = command("cache-db-fields", now, "--dry-run")
    assert code == 0 and cache_state(shared) == before, (report, error)
    code, report, error = command("cache-db-fields", now)
    # Django's own Redis backend must decode the Go-written pickles.
    assert code == 0 and cache_state(shared) == expected, (report, error, cache_state(shared), expected)
    assert 0 < shared._cache.get_client().ttl(":1:agent_checks_data_71") <= 86400
    for i in range(71, 78):
        shared.delete(f"agent_checks_data_{i}")
    count += 2

    # ---------------------------------------------------------------- core-maintenance
    from core.tasks import core_maintenance_tasks
    from celery.app.task import Task
    now = datetime(2026, 10, 2, 12, 15, tzinfo=timezone.utc)
    old, recent = now - timedelta(days=40), now - timedelta(days=5)

    def maint_setup():
        reset()
        CoreSettings.objects.update(check_history_prune_days=30, resolved_alerts_prune_days=30, agent_history_prune_days=30,
                                    debug_log_prune_days=30, audit_log_prune_days=30, clear_faults_days=30, report_history_prune_days=30)
        agent(81, last_seen=old)
        agent(82, last_seen=old, maintenance_mode=True)
        agent(83, last_seen=recent)
        for pk in (81, 82, 83):
            Agent.objects.filter(pk=pk).update(overdue_email_alert=True, overdue_text_alert=True, overdue_dashboard_alert=True)
        Check.objects.bulk_create([Check(id=81, agent_id=81, check_type="ping", ip="1.1.1.1"), Check(id=82, agent_id=82, check_type="ping", ip="1.1.1.2"),
                                   Check(id=83, agent_id=83, check_type="ping", ip="1.1.1.3")])
        CheckResult.objects.bulk_create([CheckResult(agent_id=i, assigned_check_id=i, status="failing") for i in (81, 82, 83)])
        Alert.objects.bulk_create([Alert(id=80 + i, agent_id=i, assigned_check_id=i, alert_type="check", severity="error", message="c") for i in (81, 82, 83)]
                                  + [Alert(id=90, agent_id=81, assigned_check_id=81, alert_type="check", severity="error", message="dup")])
        AutomatedTask.objects.bulk_create([
            AutomatedTask(id=81, agent_id=83, name="expired", remove_if_not_scheduled=True, expire_date=now - timedelta(minutes=1)),
            AutomatedTask(id=82, agent_id=83, name="kept", remove_if_not_scheduled=False, expire_date=now - timedelta(minutes=1)),
            AutomatedTask(id=83, agent_id=83, name="future", remove_if_not_scheduled=True, expire_date=now + timedelta(minutes=1)),
        ])
        TaskResult.objects.bulk_create([TaskResult(agent_id=83, task_id=81), TaskResult(agent_id=83, task_id=82)])
        Alert.objects.bulk_create([Alert(id=95, agent_id=83, assigned_task_id=81, alert_type="task", message="t"),
                                   Alert(id=96, agent_id=83, resolved=True, message="old resolved"),
                                   Alert(id=97, agent_id=83, resolved=True, message="recent resolved")])
        Alert.objects.filter(pk=96).update(alert_time=old)
        Alert.objects.filter(pk=97).update(alert_time=recent)
        CheckHistory.objects.bulk_create([CheckHistory(id=1, check_id=81, agent_id="sched-maint-81"), CheckHistory(id=2, check_id=81, agent_id="sched-maint-81"),
                                          CheckHistory(id=3, check_id=99, agent_id="gone"), CheckHistory(id=4, check_id=99, agent_id=None)])
        CheckHistory.objects.filter(pk=1).update(x=old)
        CheckHistory.objects.filter(pk__in=[2, 3, 4]).update(x=recent)
        AgentHistory.objects.bulk_create([AgentHistory(id=1, agent_id=83, command="old"), AgentHistory(id=2, agent_id=83, command="new")])
        AgentHistory.objects.filter(pk=1).update(time=old)
        AgentHistory.objects.filter(pk=2).update(time=recent)
        DebugLog.objects.bulk_create([DebugLog(id=1, log_level="info", log_type="system_issues", message="old"), DebugLog(id=2, log_level="info", log_type="system_issues", message="new")])
        DebugLog.objects.filter(pk=1).update(entry_time=old)
        DebugLog.objects.filter(pk=2).update(entry_time=recent)
        AuditLog.objects.all().delete()
        AuditLog.objects.bulk_create([AuditLog(id=1, username="u", action="login", object_type="user"), AuditLog(id=2, username="u", action="login", object_type="user")])
        AuditLog.objects.filter(pk=1).update(entry_time=old)
        AuditLog.objects.filter(pk=2).update(entry_time=recent)
        with connection.cursor() as cursor:
            cursor.execute("INSERT INTO reporting_reporttemplate(id,name,template_md,type,template_variables,depends_on) VALUES(81,'maint','x','markdown','','{}')")
            cursor.execute("INSERT INTO reporting_reporthistory(id,report_template_id,run_by,report_data,date_created) VALUES(1,81,'system','',%s),(2,81,'system','',%s)", [old, recent])

    def maint_state():
        with connection.cursor() as cursor:
            cursor.execute("SELECT id FROM reporting_reporthistory ORDER BY id")
            reports = cursor.fetchall()
        return (list(Agent.objects.order_by("id").values_list("id", "overdue_email_alert", "overdue_text_alert", "overdue_dashboard_alert")),
                list(CheckResult.objects.order_by("agent_id").values_list("agent_id", "status")),
                list(Alert.objects.order_by("id").values_list("id", "resolved", "resolved_on", "snoozed")),
                list(AutomatedTask.objects.order_by("id").values_list("id", flat=True)),
                list(TaskResult.objects.order_by("task_id").values_list("task_id", flat=True)),
                list(CheckHistory.objects.order_by("id").values_list("id", flat=True)),
                list(AgentHistory.objects.order_by("id").values_list("id", flat=True)),
                list(DebugLog.objects.order_by("id").values_list("id", flat=True)),
                list(AuditLog.objects.order_by("id").values_list("id", flat=True)), reports)

    maint_setup()
    with patch("django.utils.timezone.now", return_value=now), patch.object(Task, "delay", lambda self, *a, **k: self.run(*a, **k)):
        core_maintenance_tasks()
    expected = maint_state()
    maint_setup()
    before = maint_state()
    assert expected != before and expected[3] == [82, 83] and expected[5] == [2, 4], expected
    code, report, error = command("core-maintenance", now, "--dry-run")
    assert code == 0 and maint_state() == before, (report, error)
    code, report, error = command("core-maintenance", now)
    assert code == 0 and maint_state() == expected, (report, error, maint_state(), expected)
    code, report, error = command("core-maintenance", now)
    assert code == 0 and maint_state() == expected and report["rows"]["expired_tasks"] == 0, (report, error)
    maint_setup()
    CoreSettings.objects.update(check_history_prune_days=0, resolved_alerts_prune_days=0, agent_history_prune_days=0,
                                debug_log_prune_days=0, audit_log_prune_days=0, clear_faults_days=0, report_history_prune_days=0)
    with patch("django.utils.timezone.now", return_value=now), patch.object(Task, "delay", lambda self, *a, **k: self.run(*a, **k)):
        core_maintenance_tasks()
    expected = maint_state()
    maint_setup()
    CoreSettings.objects.update(check_history_prune_days=0, resolved_alerts_prune_days=0, agent_history_prune_days=0,
                                debug_log_prune_days=0, audit_log_prune_days=0, clear_faults_days=0, report_history_prune_days=0)
    code, report, error = command("core-maintenance", now)
    assert code == 0 and maint_state() == expected, (report, error)
    maint_setup()
    with ThreadPoolExecutor(max_workers=2) as pool:
        results = list(pool.map(lambda _: command("core-maintenance", now), range(2)))
    assert all(r[0] == 0 for r in results) and sum(r[1]["rows"].get("expired_tasks", 0) for r in results) == 1, results
    count += 4

    reset()
    print(f"Scheduled maintenance jobs: {count} Django/state/concurrency contracts passed")
