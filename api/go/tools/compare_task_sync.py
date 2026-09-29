"""POSIX scheduler-state sync against Django; no agent commands are sent."""
import json
import os
import subprocess
from concurrent.futures import ThreadPoolExecutor
from contextlib import nullcontext
from datetime import datetime, timezone
from unittest.mock import patch
from urllib.parse import urlparse


def run(seed, binary, dsn):
    from agents.models import Agent
    from automation.models import Policy
    from autotasks.models import AutomatedTask, TaskResult
    from clients.models import Client, Site
    from core.models import CoreSettings
    from core.tasks import sync_scheduled_tasks
    from django.core.cache import cache
    from django.db import connection

    assert urlparse(dsn).hostname in ("localhost", "127.0.0.1", "::1")
    with connection.cursor() as cursor:
        cursor.execute("SELECT current_schema()")
        assert cursor.fetchone()[0].startswith("go_contract_")
    fixed = datetime(2024, 1, 2, tzinfo=timezone.utc)
    count = 0

    def cleanup():
        Agent.objects.all().delete()
        Policy.objects.all().delete()
        AutomatedTask.objects.all().delete()

    def setup(mode="normal"):
        cleanup()
        seed()
        Policy.objects.bulk_create([Policy(id=i, name=f"Policy {i}", active=True) for i in range(31, 35)])
        CoreSettings.objects.update(server_policy_id=34)
        Client.objects.update(server_policy_id=33)
        Site.objects.update(server_policy_id=32)
        Agent.objects.bulk_create([
            Agent(id=i, agent_id=f"sync-agent-{i}", hostname=f"Host {i}", site_id=1,
                  plat=plat, monitoring_type="server", policy_id=31, version="0.1.0",
                  last_seen=fixed, maintenance_mode=True)
            for i, plat in [(31, "linux"), (32, "darwin"), (33, "windows")]
        ])
        # Include disabled tasks and a direct task whose platform list mismatches.
        AutomatedTask.objects.bulk_create([
            AutomatedTask(id=31, name="Direct disabled", agent_id=31, enabled=False, task_supported_platforms=["windows"]),
            AutomatedTask(id=32, name="Direct mac", agent_id=32),
            AutomatedTask(id=33, name="Direct windows", agent_id=33),
            *[AutomatedTask(id=i+10, name=f"Inherited {i}", policy_id=i,
                            enabled=i != 33, task_supported_platforms=["linux", "darwin"])
              for i in range(31, 35)],
            AutomatedTask(id=50, name="Windows only", policy_id=31, task_supported_platforms=["windows"]),
            AutomatedTask(id=51, name="Empty platforms", policy_id=31, task_supported_platforms=[]),
        ])
        TaskResult.objects.bulk_create([
            TaskResult(agent_id=31, task_id=31, sync_status="pendingdeletion", status="failing",
                       stdout="preserve", retcode=7, last_run=fixed, locked_at=fixed, run_status="running")
        ])
        if mode == "agent-block": Agent.objects.update(block_policy_inheritance=True)
        if mode == "site-block": Site.objects.update(block_policy_inheritance=True)
        if mode == "client-block": Client.objects.update(block_policy_inheritance=True)
        if mode == "inactive": Policy.objects.filter(pk=31).update(active=False)
        if mode == "excluded-agent": Policy.objects.get(pk=31).excluded_agents.add(31)
        if mode == "excluded-site": Policy.objects.get(pk=32).excluded_sites.add(1)
        if mode == "excluded-client": Policy.objects.get(pk=33).excluded_clients.add(1)
        if mode == "duplicate-policy":
            CoreSettings.objects.update(server_policy_id=31)
            Client.objects.update(server_policy_id=31)
            Site.objects.update(server_policy_id=31)
        if mode == "empty": Agent.objects.all().delete()
        cache.clear()

    def state():
        return list(TaskResult.objects.order_by("agent_id", "task_id").values(
            "agent_id", "task_id", "sync_status", "status", "stdout", "stderr", "retcode",
            "execution_time", "last_run", "locked_at", "run_status"))

    def command(dry=False):
        args = [str(binary), "--job", "sync-posix-tasks"] + (["--dry-run"] if dry else [])
        result = subprocess.run(args, env=os.environ | {"DATABASE_URL": dsn}, capture_output=True, text=True, timeout=40)
        return result.returncode, json.loads(result.stdout) if result.stdout else None, result.stderr

    try:
        for mode in ("normal", "agent-block", "site-block", "client-block", "inactive", "excluded-agent",
                     "excluded-site", "excluded-client", "duplicate-policy", "empty"):
            setup(mode)
            # The Python task opens NATS even when its Windows action list is empty.
            # Close that coroutine explicitly: this suite only exercises POSIX DB sync.
            with patch("core.tasks.redis_lock", return_value=nullcontext(True)), \
                 patch("core.tasks.asyncio.run", side_effect=lambda coro: coro.close()):
                sync_scheduled_tasks()
            expected = state()
            expected_counts = {"normal": 10, "agent-block": 4, "site-block": 6, "client-block": 8,
                               "inactive": 8, "excluded-agent": 9, "excluded-site": 8,
                               "excluded-client": 8, "duplicate-policy": 4, "empty": 0}
            assert len(expected) == expected_counts[mode], (mode, expected)
            assert all(row["agent_id"] != 33 for row in expected)
            setup(mode)
            before = state()
            code, stats, error = command(dry=True)
            assert code == 0 and state() == before and stats["created"] == len(expected)-len(before), (mode, stats, error)
            code, stats, error = command()
            assert code == 0 and state() == expected and stats["created"] == len(expected)-len(before), (mode, expected, state(), stats, error)
            code, stats, error = command()
            assert code == 0 and stats["created"] == 0 and state() == expected, (mode, stats, error)
            count += 1

        setup()
        before = state()
        with ThreadPoolExecutor(max_workers=2) as executor:
            results = list(executor.map(lambda _: command(), range(2)))
        assert all(result[0] == 0 for result in results), results
        assert sum(result[1]["created"] for result in results) == len(state())-len(before)
        assert len(state()) == 10, state()
        count += 1

        setup()
        before = state()
        with connection.cursor() as cursor:
            cursor.execute("ALTER TABLE autotasks_taskresult ADD CONSTRAINT reject_sync CHECK (agent_id <> 32) NOT VALID")
        try:
            code, _, _ = command()
            assert code != 0 and state() == before, "sync failure did not roll back the whole job"
        finally:
            with connection.cursor() as cursor:
                cursor.execute("ALTER TABLE autotasks_taskresult DROP CONSTRAINT reject_sync")
        count += 1
        print(f"POSIX task sync: {count} Django/dry-run/concurrency/rollback contracts passed")
        return count
    finally:
        cleanup()
        seed()
