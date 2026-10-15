"""Check reset/bulk-run, task run, script test/download and software uninstall
contracts. Isolated DB and loopback NATS responder only; no real agents."""
import copy
import hashlib
import json
import time
from contextlib import ExitStack
from datetime import datetime, timezone
from unittest.mock import AsyncMock, patch

from nats_fixture import responder

A31, A32, A33 = "actions-contract-agent-0031", "actions-contract-agent-0032", "actions-contract-agent-0033"
MISSING = "actions-contract-agent-9999"
PERMS = ("can_list_checks", "can_manage_checks", "can_run_checks", "can_run_autotasks", "can_run_scripts",
         "can_list_scripts", "can_manage_scripts", "can_manage_software", "can_send_cmd")


def run(seed, go_request, snapshot):
    from accounts.models import Role, User
    from agents.models import Agent, AgentHistory
    from alerts.models import Alert, MatrixChannel
    from automation.models import Policy
    from autotasks.models import AutomatedTask, TaskResult
    from checks.models import Check, CheckResult
    from clients.models import Client, Site
    from django.core.cache import cache
    from django.db import connection
    from logs.models import DebugLog
    from rest_framework.test import APIClient
    from scripts.models import Script, ScriptSnippet

    with connection.cursor() as cursor:
        cursor.execute("SELECT current_schema()")
        assert cursor.fetchone()[0].startswith("go_contract_"), "only disposable contract schemas are allowed"
    fixed = datetime(2024, 1, 2, 3, 4, 5, 123400, tzinfo=timezone.utc)
    count = 0

    def setup(scope="all", denied=(), matrix=False, open_alerts=True, maintenance=False):
        Agent.objects.all().delete(); Policy.objects.all().delete(); Script.objects.all().delete()
        ScriptSnippet.objects.all().delete(); MatrixChannel.objects.all().delete(); DebugLog.objects.all().delete()
        seed()
        Client.objects.bulk_create([Client(id=31, name="A"), Client(id=32, name="B")])
        Site.objects.bulk_create([Site(id=31, name="A1", client_id=31), Site(id=32, name="B1", client_id=32), Site(id=33, name="A2", client_id=31)])
        Policy.objects.bulk_create([Policy(id=31, name="Policy", active=True), Policy(id=32, name="Unassigned", active=True)])
        Agent.objects.bulk_create([
            Agent(id=31, agent_id=A31, hostname="Host ü", site_id=31, plat="windows", monitoring_type="server", policy_id=31),
            Agent(id=32, agent_id=A32, hostname="Linux", site_id=32, plat="linux", monitoring_type="server"),
            Agent(id=33, agent_id=A33, hostname="Other", site_id=33, plat="windows", monitoring_type="workstation"),
        ])
        Agent.objects.update(created_time=fixed, modified_time=fixed)
        Agent.objects.filter(pk=31).update(maintenance_mode=maintenance)
        Script.objects.bulk_create([Script(id=31, name="Test ü", shell="powershell", script_body="Write {{snip}}\n{{ missing }}"),
                                    Script(id=32, name="Plain", shell="weird", script_body="")])
        ScriptSnippet.objects.bulk_create([ScriptSnippet(id=31, name="snip", code="'snippet \\ ü'", shell="powershell")])
        Check.objects.bulk_create([
            Check(id=31, agent_id=31, check_type="ping", name="Ping ü", ip="192.0.2.1", alert_severity="error"),
            Check(id=32, agent_id=31, check_type="diskspace", disk="C:", warning_threshold=20),
            Check(id=33, agent_id=31, check_type="memory"),
            Check(id=34, policy_id=31, check_type="winsvc", svc_name="spooler", svc_display_name="Spooler", alert_severity="info"),
            Check(id=35, agent_id=32, check_type="ping", name="Linux ping", ip="192.0.2.2"),
            Check(id=36, policy_id=32, check_type="ping", name="Unassigned", ip="192.0.2.3"),
            Check(id=37, agent_id=31, check_type="ping", name="Null severity", ip="192.0.2.4", alert_severity=None),
        ])
        CheckResult.objects.bulk_create([
            CheckResult(id=31, agent_id=31, assigned_check_id=31, status="failing", fail_count=3, more_info="x"),
            CheckResult(id=32, agent_id=31, assigned_check_id=32, status="failing"),
            CheckResult(id=34, agent_id=31, assigned_check_id=34, status="failing", alert_severity="error"),
            CheckResult(id=35, agent_id=32, assigned_check_id=35, status="failing"),
            CheckResult(id=36, agent_id=31, assigned_check_id=36, status="failing"),
            CheckResult(id=37, agent_id=31, assigned_check_id=37, status="pending"),
        ])
        if open_alerts:
            Alert.objects.bulk_create([
                Alert(id=31, agent_id=31, assigned_check_id=31, alert_type="check", severity="error", message="a", snoozed=True, snooze_until=fixed),
                Alert(id=32, agent_id=31, assigned_check_id=31, alert_type="check", severity="error", message="b"),
                Alert(id=33, agent_id=31, assigned_check_id=34, alert_type="check", severity="info", message="c"),
                Alert(id=34, agent_id=32, assigned_check_id=35, alert_type="check", severity="warning", message="d"),
                Alert(id=35, agent_id=31, assigned_check_id=31, alert_type="check", resolved=True, resolved_on=fixed, message="old"),
            ])
            Alert.objects.update(alert_time=fixed)
        if matrix:
            MatrixChannel.objects.bulk_create([MatrixChannel(id=31, name="m", homeserver="https://m.example", room_id="!r", token_key="k", enabled=True)])
            Agent.objects.get(pk=31).matrix_channels.add(31)
        AutomatedTask.objects.bulk_create([
            AutomatedTask(id=31, agent_id=31, name="Agent task ü"),
            AutomatedTask(id=32, policy_id=31, name="Policy task"),
            AutomatedTask(id=33, agent_id=32, name="Linux task"),
        ])
        TaskResult.objects.bulk_create([TaskResult(id=31, agent_id=32, task_id=33, status="failing", stdout="kept")])
        with connection.cursor() as cursor:
            for table in ("alerts_alert", "autotasks_taskresult", "agents_agenthistory"):
                cursor.execute(f"SELECT setval(pg_get_serial_sequence('{table}','id'),100,false)")
        Role.objects.filter(pk=1).update(**{perm: perm not in denied for perm in PERMS})
        role = Role.objects.get(pk=1); role.can_view_clients.clear(); role.can_view_sites.clear()
        if scope == "client31": role.can_view_clients.add(31)
        if scope == "site32": role.can_view_sites.add(32)
        cache.clear()

    def normalize(rows, *fields):
        for row in rows:
            for field in fields:
                value = row.get(field)
                if isinstance(value, datetime) and value != fixed:
                    assert abs((value - datetime.now(timezone.utc)).total_seconds()) < 10, (field, value)
                    row[field] = "<now>"
        return rows

    def state(auth=True):
        alerts = normalize(list(Alert.objects.order_by("id").values()), "alert_time", "resolved_on")
        # Django's rejected NULL-severity inserts consume sequence values; ids are not part of the contract.
        for row in alerts:
            row["id"] = row["id"] if row["id"] < 100 else "<new>"
        return {
            "base": {k: v for k, v in snapshot().items() if auth or k != "tokens"},
            "results": list(CheckResult.objects.order_by("id").values()),
            "alerts": alerts,
            "tasks": list(TaskResult.objects.order_by("id").values()),
            "history": normalize(list(AgentHistory.objects.order_by("id").values()), "time"),
            "debug": normalize(list(DebugLog.objects.order_by("id").values("entry_time", "agent_id", "log_level", "log_type", "message")), "entry_time"),
        }

    def reference_request(method, path, data, user):
        client = APIClient()
        client.credentials(HTTP_AUTHORIZATION="Token " + hashlib.sha256(f"contract-user-{user}".encode()).hexdigest())
        body = json.dumps(data) if data is not None else ""
        response = client.generic(method, path, body, content_type="application/json")
        return response.status_code, json.loads(response.content) if response.content else None

    def compare(method, path, data=None, *, user=1, setup_args=None, reply="ok", label=None):
        nonlocal count
        setup_args = setup_args or {}
        setup(**setup_args)
        calls = []

        async def nats_cmd(self, payload, timeout=30, wait=True):
            calls.append({"subject": self.agent_id, "payload": copy.deepcopy(payload), "timeout": timeout if wait else None})
            return reply if wait else None

        async def bulk(*, items):
            calls.extend({"subject": subject, "payload": payload, "timeout": None} for subject, payload in items)

        from autotasks.tasks import run_win_task
        with patch.object(Agent, "nats_cmd", autospec=True, side_effect=nats_cmd), \
                patch("checks.views.abulk_nats_command", new=AsyncMock(side_effect=bulk)), \
                patch("autotasks.tasks.run_win_task.delay", side_effect=lambda **kw: run_win_task(**kw)), \
                patch("celery.app.task.Task.apply_async") as jobs:
            expected = reference_request(method, path, data, user)
            jobs.assert_not_called()
        expected_state = state()
        setup(**setup_args)
        with ExitStack() as stack:
            # Only script tests are requests; everything else is a publish without a reply subject.
            peers = {a: stack.enter_context(responder(a, [reply if "/test/" in path else None])) for a in (A31, A32, A33)}
            actual = go_request(method, path, data, user_id=user)
            # Publishes are flushed to the broker before the response, but reach
            # the subscribers asynchronously; wait briefly, then check for extras.
            deadline = time.monotonic() + 2
            while sum(len(p.messages) for p in peers.values()) < len(calls) and time.monotonic() < deadline:
                time.sleep(0.02)
            time.sleep(0.05)
        assert actual == expected, (label, method, path, data, user, setup_args, expected, actual)
        sent = sorted(((a, m) for a, p in peers.items() for m in p.messages), key=lambda x: x[0])
        want = sorted(((c["subject"], c["payload"]) for c in calls), key=lambda x: x[0])
        assert sent == want, ("NATS mismatch/retry", path, data, want, sent)
        actual_state = state()
        assert actual_state == expected_state, ("state mismatch", method, path, data, user, setup_args,
                                                {k: (expected_state[k], actual_state[k]) for k in expected_state if expected_state[k] != actual_state[k]})
        count += 1

    def go_only(method, path, data, status, *, user=1, setup_args=None, body=None, reply="ok", messages=0):
        """Intentional differences: Go validates/rejects before side effects."""
        nonlocal count
        setup(**(setup_args or {}))
        before = state(auth=False)
        with ExitStack() as stack:
            peers = [stack.enter_context(responder(a, [reply if "/test/" in path else None])) for a in (A31, A32, A33)]
            result = go_request(method, path, data, user_id=user)
            time.sleep(0.1)
        assert result[0] == status and (body is None or result[1] == body), (path, data, result)
        assert sum(len(p.messages) for p in peers) == messages, (path, data)
        if messages == 0:
            after = state(auth=False)
            assert after == before, (path, data, {k: (before[k], after[k]) for k in before if before[k] != after[k]})
        count += 1

    try:
        users = [(1, {}), (3, {}), (6, {}), (2, {"scope": "all"}), (2, {"scope": "client31"}), (2, {"scope": "site32"})]
        # Check result reset.
        for user, args in users + [(2, {"denied": ("can_manage_checks",)})]:
            for pk in (31, 34, 35, 999):
                compare("POST", f"/checks/{pk}/reset/", user=user, setup_args=args)
            compare("GET", "/checks/31/reset/", user=user, setup_args=args)
            compare("PUT", "/checks/31/reset/", user=user, setup_args=args)
        for pk in (31, 32, 37, 34, 36):
            compare("POST", f"/checks/{pk}/reset/", setup_args={"open_alerts": False})
        for pk in (31, 34, 35):
            compare("POST", f"/checks/{pk}/reset/", setup_args={"matrix": True, "open_alerts": False})
        # Django creates the hidden alert, then fails on NULL severity with 500
        # after saving the status. Go keeps that state and answers success.
        for pk, severity in ((32, "warning"), (37, None)):
            setup(matrix=True, open_alerts=False)
            assert go_request("POST", f"/checks/{pk}/reset/") == (200, "The check status was reset")
            result = CheckResult.objects.get(pk=pk)
            assert (result.status, result.alert_severity) == ("passing", severity) and not Alert.objects.exists()
            count += 1
        for user, args in users + [(2, {"denied": ("can_manage_checks",)}), (2, {"denied": ("can_list_checks",)})]:
            for agent in (A31, A32, MISSING):
                compare("POST", f"/checks/{agent}/resetall/", user=user, setup_args=args)
                compare("GET", f"/checks/{agent}/resetall/", user=user, setup_args=args)
        for args in ({"matrix": True}, {"matrix": True, "open_alerts": False}, {"open_alerts": False}):
            compare("POST", f"/checks/{A31}/resetall/", setup_args=args)
        compare("POST", f"/checks/{A31}/resetall/", setup_args={"maintenance": True})
        compare("POST", "/checks/31/reset/", setup_args={"maintenance": True, "matrix": True})

        # Bulk check runs. The site-only role is excluded for client targets:
        # Go deliberately limits agents to the user's scope.
        for user, args in users + [(2, {"denied": ("can_run_checks",)})]:
            for target in ("client/31", "client/32", "site/31", "site/32", "site/33", "client/999", "site/999", "agent/31"):
                if args.get("scope") == "site32" and target.startswith("client/31"):
                    continue
                compare("POST", f"/checks/{target}/csbulkrun/", user=user, setup_args=args)
            compare("GET", "/checks/site/31/csbulkrun/", user=user, setup_args=args)
        go_only("POST", "/checks/client/31/csbulkrun/", None, 400, user=2, setup_args={"scope": "site32"}, body="No agents matched query")

        # Task runs: the Celery task runs inline in the reference.
        bodies = [None, {}, {"agent_id": A31}, {"agent_id": A32}, {"agent_id": A33}, {"agent_id": MISSING}, {"agent_id": 5}, {"agent_id": None}]
        for user, args in users + [(2, {"denied": ("can_run_autotasks",)})]:
            for pk in (31, 32, 33, 999):
                for body in bodies:
                    compare("POST", f"/tasks/{pk}/run/", body, user=user, setup_args=args)
            compare("GET", "/tasks/31/run/", user=user, setup_args=args)

        # Script tests and downloads.
        test = {"code": "Write {{snip}} {{agent.hostname}}", "shell": "powershell", "timeout": 30, "run_as_user": False,
                "args": ["-Name {{agent.hostname}}", "plain ü", "{{agent.description}}"], "env_vars": ["HOST={{agent.hostname}}", "X=a=b"]}
        for user, args in users + [(2, {"denied": ("can_run_scripts",)})]:
            for agent in (A31, A32, MISSING):
                compare("POST", f"/scripts/{agent}/test/", test, user=user, setup_args=args, reply={"stdout": "ok ü", "stderr": "", "retcode": 0, "execution_time": 1.5})
            compare("GET", f"/scripts/{A31}/test/", user=user, setup_args=args)
        for changes in ({"shell": "cmd", "args": ["a b", "{{agent.hostname}}"]}, {"args": None, "env_vars": None}, {"run_as_user": True, "timeout": 45}, {"code": ""}):
            compare("POST", f"/scripts/{A31}/test/", {**test, **changes}, reply="plain output")
        for reply in ("", ["a", 1], None):
            go_only("POST", f"/scripts/{A31}/test/", {**test, "timeout": 1}, 400 if reply is None else 200, reply=reply, messages=1)
        # Unsupported template lookups are rejected before dispatch, as in /runscript/.
        for changes in ({"args": ["{{agent.missing_field_value}}"]}, {"timeout": 0}, {"timeout": 181}, {"timeout": "x"}, {"timeout": 1.5}, {"code": None}, {"shell": 3}, {"args": "a"}, {"env_vars": [1]}, {"run_as_user": "no"}):
            go_only("POST", f"/scripts/{A31}/test/", {**test, **changes}, 400)
        for user, args in users + [(2, {"denied": ("can_list_scripts",)}), (2, {"denied": ("can_manage_scripts",)})]:
            for path in ("/scripts/31/download/", "/scripts/31/download/?with_snippets=false", "/scripts/31/download/?with_snippets=true&with_snippets=false",
                         "/scripts/32/download/", "/scripts/999/download/"):
                compare("GET", path, user=user, setup_args=args)
            compare("HEAD", "/scripts/31/download/", user=user, setup_args=args)
            compare("POST", "/scripts/31/download/", user=user, setup_args=args)

        # Software uninstall.
        uninstall = {"name": "App ü", "command": "msiexec /x {GUID} /qn", "timeout": 1800, "run_as_user": False}
        for user, args in users + [(2, {"denied": ("can_manage_software",)}), (2, {"denied": ("can_send_cmd",)})]:
            for agent in (A31, A32, MISSING):
                compare("POST", f"/software/{agent}/uninstall/", uninstall, user=user, setup_args=args)
            compare("GET", f"/software/{A31}/uninstall/", user=user, setup_args=args)
        for changes in ({"command": "C:\\Program Files\\TacticalAgent\\UNINS000.exe"}, {"run_as_user": True, "timeout": 60}):
            compare("POST", f"/software/{A31}/uninstall/", {**uninstall, **changes})
        for changes in ({"timeout": 0}, {"timeout": None}, {"name": None}, {"command": 1}, {"run_as_user": "x"}):
            go_only("POST", f"/software/{A31}/uninstall/", {**uninstall, **changes}, 400)
        print(f"Agent action contracts: {count} comparisons passed")
        return count
    finally:
        Agent.objects.all().delete(); Policy.objects.all().delete(); seed()
