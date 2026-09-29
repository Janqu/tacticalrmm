"""Availability transition parity using real Django tasks; all transports disabled."""
import json
import os
import subprocess
from concurrent.futures import ThreadPoolExecutor
from contextlib import nullcontext
from datetime import datetime, timedelta, timezone
from unittest.mock import patch
from urllib.parse import urlparse


def run(seed, binary, dsn):
    from agents.models import Agent
    from agents.tasks import agent_outages_task
    from alerts.models import Alert, AlertTemplate
    from core.models import CoreSettings
    from core.tasks import resolve_alerts_task
    from django.core.cache import cache
    from django.db import connection

    assert urlparse(dsn).hostname in ("localhost", "127.0.0.1", "::1")
    with connection.cursor() as cursor:
        cursor.execute("SELECT current_schema()")
        assert cursor.fetchone()[0].startswith("go_contract_")
    now = datetime(2026, 9, 25, 12, tzinfo=timezone.utc)
    count = 0

    def setup(mode):
        Agent.objects.all().delete()
        AlertTemplate.objects.all().delete()
        seed()
        CoreSettings.objects.update(smtp_host="", alert_template_id=None)
        for i, minutes in enumerate((31, 10, 30, 5, None, 0), 51):
            Agent.objects.bulk_create([Agent(id=i, agent_id=f"availability-{i}", hostname=f"Host {i}", site_id=1,
                plat="linux", monitoring_type="server", version="2.0.0", offline_time=5, overdue_time=30,
                overdue_dashboard_alert=True, last_seen=now-timedelta(minutes=minutes) if minutes is not None else None)])
        if mode in ("recovery", "duplicates", "maintenance", "legacy", "prerelease"):
            for i in range(51, 57):
                Alert.objects.bulk_create([Alert(id=i, agent_id=i, alert_type="availability", severity="error", hidden=False,
                    snoozed=True, snooze_until=now+timedelta(hours=1), message=f"existing {i}")])
            Alert.objects.all().update(alert_time=now-timedelta(days=1))
        if mode == "duplicates":
            Alert.objects.bulk_create([Alert(id=101, agent_id=51, severity="warning", hidden=True, message="newest")])
            Alert.objects.filter(pk=101).update(alert_time=now-timedelta(hours=1))
        if mode == "maintenance": Agent.objects.update(maintenance_mode=True)
        if mode == "legacy": Agent.objects.update(version="1.5.9")
        if mode == "prerelease": Agent.objects.update(version="1.6.0rc1")
        if mode == "disabled": Agent.objects.update(overdue_dashboard_alert=False)
        if mode == "template":
            AlertTemplate.objects.bulk_create([AlertTemplate(id=51, name="fixture", is_active=True, agent_always_alert=True,
                agent_script_actions=False)])
            CoreSettings.objects.update(alert_template_id=51)
            Agent.objects.update(overdue_dashboard_alert=False)
        cache.clear()
        # Python stores the effective template on each agent through its separate
        # refresh task; compare against a fully refreshed source configuration.
        from alerts.tasks import cache_agents_alert_template
        cache_agents_alert_template()

    def state():
        return list(Alert.objects.order_by("agent_id", "message").values("agent_id", "alert_type", "message", "alert_time",
            "severity", "hidden", "resolved", "resolved_on", "snoozed", "snooze_until", "email_sent", "resolved_email_sent"))

    def command(dry=False):
        result = subprocess.run([str(binary), "--job", "agent-availability", "--now", now.isoformat(), *(["--dry-run"] if dry else [])],
            env=os.environ | {"DATABASE_URL": dsn, "QDT_EMAIL_DELIVERIES_ENABLED": "false", "QDT_MATRIX_DELIVERIES_ENABLED": "false"},
            capture_output=True, text=True, timeout=40)
        return result.returncode, json.loads(result.stdout) if result.stdout else None, result.stderr

    try:
        for mode in ("normal", "recovery", "duplicates", "maintenance", "legacy", "prerelease", "disabled", "template"):
            setup(mode)
            with patch("agents.tasks.redis_lock", return_value=nullcontext(True)), patch("core.tasks.redis_lock", return_value=nullcontext(True)), patch("django.utils.timezone.now", return_value=now):
                agent_outages_task()
                resolve_alerts_task()
            expected = state()
            setup(mode)
            before = state()
            code, stats, error = command(True)
            assert code==0 and state()==before, (mode, stats, error)
            code, stats, error = command()
            assert code==0 and state()==expected, (mode, stats, error, expected, state())
            code, stats, error = command()
            assert code==0 and stats["created"]==0 and stats["resolved"]==0 and state()==expected, (mode, stats, error)
            count += 1
        setup("normal")
        with ThreadPoolExecutor(max_workers=2) as executor:
            results = list(executor.map(lambda _: command(), range(2)))
        assert all(row[0]==0 for row in results) and sum(row[1]["created"] for row in results)==1 and Alert.objects.count()==1, results
        count += 1
        print(f"Agent availability: {count} Django/state/concurrency contracts passed")
    finally:
        Agent.objects.all().delete()
        AlertTemplate.objects.all().delete()
        seed()
