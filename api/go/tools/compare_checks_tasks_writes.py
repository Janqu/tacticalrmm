"""Check/task writes: DRF validation, scope, audit, cache and deferred sync state.

Django's Celery side effects are replayed after each Django request with NATS
answering "timeout", which yields the state Go commits for its durable jobs:
create_win_task_schedule -> TaskResult initial (Windows) / synced (POSIX),
delete_win_task_schedule -> pendingdeletion (Windows) / deleted (POSIX).
remove_orphaned_win_tasks (name-only fleet sweep) is intentionally not issued.
"""
import hashlib
import json
import re
from datetime import datetime, timezone
from unittest.mock import patch

GENERATED = re.compile(r"^TacticalRMM_[A-Za-z]{35}$")
WIN, LNX, OUT, OLD, BAD = ("ckt-agent-windows-0000000001", "ckt-agent-linux-00000000002",
                           "ckt-agent-outside-0000000003", "ckt-agent-oldwin-00000000004",
                           "ckt-agent-badver-00000000005")


def run(seed, go_request, snapshot, redis_url):
    from accounts.models import Role, User
    from agents.models import Agent
    from alerts.models import Alert
    from automation.models import Policy
    from autotasks import tasks as autotask_jobs
    from autotasks.models import AutomatedTask, TaskResult
    from checks.models import Check, CheckResult
    from clients.models import Client, Site
    from core.models import CustomField
    from django.core.cache import cache
    from django.core.management.color import no_style
    from django.db import connection
    from rest_framework.test import APIClient
    from scripts.models import Script
    from tacticalrmm.cache import TacticalRedisCache

    fixed = datetime(2024, 1, 2, 3, 4, 5, 123400, tzinfo=timezone.utc)
    real_cache = TacticalRedisCache(redis_url, {})
    cache_keys = [f"agent_{WIN}_checks", f"agent_{LNX}_checks", "site_server_windows_1_checks",
                  "site_server_windows_1_policy_91_checks", f"agent_{WIN}_tasks",
                  "site_server_windows_1_tasks", "ckt_unrelated_keep"]

    def cleanup():
        AutomatedTask.objects.all().delete()
        Check.objects.all().delete()
        Agent.objects.all().delete()
        Policy.objects.all().delete()
        Script.objects.all().delete()
        CustomField.objects.all().delete()

    def setup(scope="all"):
        cleanup()
        seed()
        Role.objects.filter(pk=1).update(can_manage_checks=scope != "denied", can_manage_autotasks=scope != "denied")
        role = Role.objects.get(pk=1)
        role.can_view_clients.clear()
        role.can_view_sites.clear()
        if scope == "scoped":
            role.can_view_sites.add(1)
        if scope == "installer":
            User.objects.filter(pk=6).update(role_id=1)
        Client.objects.bulk_create([Client(id=91, name="Other")])
        Site.objects.bulk_create([Site(id=91, client_id=91, name="Other")])
        Agent.objects.bulk_create([
            Agent(id=91, agent_id=WIN, hostname="win", site_id=1, plat="windows", version="2.7.0", monitoring_type="server"),
            Agent(id=92, agent_id=LNX, hostname="lnx", site_id=1, plat="linux", version="2.5.0", monitoring_type="server"),
            Agent(id=93, agent_id=OUT, hostname="out", site_id=91, plat="windows", version="2.7.0", monitoring_type="server"),
            Agent(id=94, agent_id=OLD, hostname="old", site_id=1, plat="windows", version="2.5.9", monitoring_type="server"),
            Agent(id=95, agent_id=BAD, hostname="bad", site_id=1, plat="windows", version="not a version", monitoring_type="server"),
        ])
        Policy.objects.bulk_create([Policy(id=91, name="Policy ü"), Policy(id=92, name="Empty")])
        Script.objects.bulk_create([Script(id=91, name="Probe script")])
        CustomField.objects.bulk_create([CustomField(id=91, model="agent", name="Collector", type="text")])
        Check.objects.bulk_create([
            Check(id=91, agent_id=91, check_type="diskspace", disk="C:", warning_threshold=20, error_threshold=10),
            Check(id=92, agent_id=91, check_type="cpuload", warning_threshold=70, error_threshold=90),
            Check(id=93, policy_id=91, check_type="memory", warning_threshold=70, error_threshold=90),
            Check(id=94, agent_id=93, check_type="ping", name="Outside", ip="192.0.2.1"),
            Check(id=95, agent_id=91, check_type="script", script_id=91, script_args=["a", None]),
            Check(id=96, agent_id=91, check_type="eventlog", name="Events", log_name="System", event_id=7),
            Check(id=97, agent_id=92, check_type="diskspace", disk=None),
            Check(id=98, policy_id=91, check_type="winsvc", svc_name="spooler", svc_display_name="Spooler"),
        ])
        AutomatedTask.objects.bulk_create([
            AutomatedTask(id=91, agent_id=91, name="Daily", task_type="daily", run_time_date=fixed, daily_interval=1,
                          win_task_name="ckt-daily", assigned_check_id=91, actions=[{"type": "cmd", "command": "echo", "timeout": 30, "shell": "cmd"}]),
            AutomatedTask(id=92, agent_id=92, name="Linux", win_task_name="ckt-linux", task_supported_platforms=["linux"]),
            AutomatedTask(id=93, policy_id=91, name="Weekly", task_type="weekly", run_time_date=fixed, weekly_interval=1,
                          run_time_bit_weekdays=3, win_task_name="ckt-weekly"),
            AutomatedTask(id=94, policy_id=91, name="Manual policy", win_task_name="ckt-manual"),
            AutomatedTask(id=95, agent_id=93, name="Outside", win_task_name="ckt-outside"),
        ])
        TaskResult.objects.bulk_create([
            TaskResult(id=91, agent_id=91, task_id=91, sync_status="synced"),
            TaskResult(id=92, agent_id=91, task_id=93, sync_status="synced"),
            TaskResult(id=93, agent_id=94, task_id=93, sync_status="initial"),
            TaskResult(id=94, agent_id=92, task_id=93, sync_status="synced"),
            TaskResult(id=95, agent_id=93, task_id=94, sync_status="notsynced"),
            TaskResult(id=96, agent_id=92, task_id=92, sync_status="synced"),
        ])
        CheckResult.objects.bulk_create([CheckResult(id=91, assigned_check_id=91, agent_id=91)])
        Alert.objects.bulk_create([Alert(id=91, agent_id=91, assigned_check_id=91, alert_type="check"),
                                   Alert(id=92, agent_id=91, assigned_task_id=91, alert_type="task")])
        Check.objects.update(created_time=fixed, modified_time=fixed)
        AutomatedTask.objects.update(created_time=fixed, modified_time=fixed)
        Alert.objects.update(alert_time=fixed)
        with connection.cursor() as cursor:
            for sql in connection.ops.sequence_reset_sql(no_style(), [Check, AutomatedTask, TaskResult, CheckResult, Alert]):
                cursor.execute(sql)
        cache.clear()
        for key in cache_keys:
            real_cache.set(key, "retained")

    def normalize(value, key=None):
        if isinstance(value, dict):
            return {k: normalize(v, k) for k, v in value.items()}
        if isinstance(value, list):
            return [normalize(v) for v in value]
        if isinstance(value, str) and GENERATED.match(value):
            return "generated task name"
        if isinstance(value, datetime) and key in {"created_time", "modified_time", "alert_time"} and value != fixed:
            assert abs((value - datetime.now(timezone.utc)).total_seconds()) < 10, (key, value)
            return "current timestamp"
        return value

    def state():
        out = {m._meta.db_table: normalize(list(m.objects.order_by("id").values()))
               for m in (Check, CheckResult, AutomatedTask, TaskResult, Alert)}
        out["base"] = normalize(snapshot())
        out["cache"] = [real_cache.get(key) for key in cache_keys]
        return out

    async def nats_timeout(self, *args, **kwargs):
        return "timeout"

    def without_tokens(value):
        return {**value, "base": {k: v for k, v in value["base"].items() if k != "tokens"}}

    count = 0

    def django(method, path, data, user):
        client = APIClient(raise_request_exception=False)
        client.credentials(HTTP_AUTHORIZATION="Token " + hashlib.sha256(f"contract-user-{user}".encode()).hexdigest())
        body = json.dumps(data) if data is not None else ""
        with patch("checks.models.cache", real_cache), patch("autotasks.models.cache", real_cache), \
                patch.object(autotask_jobs.create_win_task_schedule, "delay") as create, \
                patch.object(autotask_jobs.delete_win_task_schedule, "delay") as delete, \
                patch.object(autotask_jobs.remove_orphaned_win_tasks, "delay"):
            response = client.generic(method, path, body, content_type="application/json")
        with patch("agents.models.Agent.nats_cmd", nats_timeout):
            for call in create.call_args_list:
                autotask_jobs.create_win_task_schedule(*call.args, **call.kwargs)
            for call in delete.call_args_list:
                autotask_jobs.delete_win_task_schedule(*call.args, **call.kwargs)
        return response.status_code, (json.loads(response.content) if response.content and response.status_code < 500 else None)

    def compare(method, path, data=None, scope="all", user=1):
        nonlocal count
        setup(scope)
        expected = django(method, path, data, user)
        expected_state = state()
        setup(scope)
        actual = go_request(method, path, data, user_id=user)
        if actual[0] >= 500:
            actual = (actual[0], None)
        assert actual == expected, (method, path, str(data)[:300], scope, user, expected, actual)
        actual_state = state()
        assert actual_state == expected_state, (method, path, str(data)[:300], "state mismatch",
                                                {k: (expected_state[k], actual_state[k]) for k in expected_state if expected_state[k] != actual_state[k]})
        count += 1

    def safer(method, path, data, scope="scoped", user=2, status=403):
        """Go rejects what Django allows; state must stay untouched."""
        nonlocal count
        setup(scope)
        baseline = without_tokens(state())
        actual = go_request(method, path, data, user_id=user)
        assert actual[0] == status and without_tokens(state()) == baseline, (method, path, data, actual)
        count += 1

    cmd = [{"type": "cmd", "command": "whoami", "timeout": 30, "shell": "cmd"}]
    try:
        # Authentication, permission and scope ordering for every route.
        routes = [("POST", "/checks/", {"agent": WIN, "check_type": "memory", "warning_threshold": 50, "error_threshold": 80}),
                  ("POST", "/automation/policies/91/checks/", {"policy": 91, "check_type": "memory"}),
                  ("PUT", "/checks/91/", {"warning_threshold": 25}), ("DELETE", "/checks/91/", None),
                  ("POST", "/tasks/", {"agent": WIN, "name": "N", "task_type": "manual", "actions": cmd}),
                  ("POST", "/automation/policies/91/tasks/", {"policy": 91, "name": "N", "task_type": "manual", "actions": cmd}),
                  ("PUT", "/tasks/91/", {"name": "Renamed"}), ("DELETE", "/tasks/91/", None)]
        for scope, user in [("all", 2), ("denied", 2), ("all", 3), ("all", 4), ("installer", 6), ("all", 5)]:
            for method, path, data in routes:
                compare(method, path, data, scope, user)
        for method, path, data in [("POST", "/checks/", {"agent": OUT, "check_type": "memory"}),
                                   ("PUT", "/checks/94/", {"name": "x"}), ("DELETE", "/checks/94/", None),
                                   ("POST", "/tasks/", {"agent": OUT, "name": "x", "task_type": "manual", "actions": cmd}),
                                   ("PUT", "/tasks/95/", {"name": "x"}), ("DELETE", "/tasks/95/", None),
                                   ("PUT", "/checks/93/", {"name": "policy ok"}), ("PUT", "/tasks/94/", {"name": "policy ok"})]:
            compare(method, path, data, "scoped", 2)

        # Check creation: CheckSerializer(partial=True).validate and view quirks.
        agent_checks = [
            {"check_type": "diskspace", "disk": "D:", "warning_threshold": "30", "error_threshold": 10.0, "created_by": "Custom"},
            {"check_type": "diskspace", "disk": "C", "warning_threshold": 30, "error_threshold": 10},
            {"check_type": "diskspace", "disk": "", "warning_threshold": 30, "error_threshold": 10},
            {"check_type": "diskspace", "disk": "D:", "warning_threshold": 0, "error_threshold": None},
            {"check_type": "diskspace", "disk": "D:", "warning_threshold": 5, "error_threshold": 10},
            {"check_type": "diskspace", "disk": "D:", "warning_threshold": None, "error_threshold": 10},
            {"check_type": "diskspace", "disk": "D:", "warning_threshold": 20},
            {"check_type": "diskspace", "warning_threshold": 20, "error_threshold": 10},
            {"check_type": "diskspace", "disk": None, "warning_threshold": 20, "error_threshold": 10},
            {"check_type": "ping", "name": "Gateway", "ip": "192.0.2.1"}, {"check_type": "ping", "ip": "10.0.0.1/8"},
            {"check_type": "ping", "ip": "2001:db8::1"}, {"check_type": "ping", "ip": "example.com"},
            {"check_type": "ping", "ip": "bücher.de"}, {"check_type": "ping", "ip": "999.1.1.1"},
            {"check_type": "ping", "ip": "bad host"}, {"check_type": "ping", "ip": None}, {"check_type": "ping"},
            {"check_type": "cpuload", "warning_threshold": 50, "error_threshold": 80},
            {"check_type": "memory", "warning_threshold": 90, "error_threshold": 80},
            {"check_type": "memory", "warning_threshold": 0, "error_threshold": 0},
            {"check_type": "memory", "warning_threshold": 50, "error_threshold": 80, "fails_b4_alert": "3", "run_interval": 60},
            {"check_type": "eventlog", "name": "Wild", "event_id_is_wildcard": True, "event_id": 4625, "log_name": "Security",
             "event_type": "AUDIT_FAILURE", "fail_when": "contains", "search_last_days": 1, "event_message": "  text  "},
            {"check_type": "eventlog", "name": "Exact", "event_id_is_wildcard": "0", "event_id": 4625},
            {"check_type": "eventlog", "name": "Missing wildcard"},
            {"check_type": "script", "script": 91, "script_args": ["-x", None, ""], "env_vars": ["A=1"],
             "info_return_codes": [1, "2"], "warning_return_codes": [-3], "success_return_codes": [0], "timeout": 30},
            {"check_type": "script", "script": 999}, {"check_type": "script"},
            {"check_type": "winsvc", "svc_name": "spooler", "svc_display_name": "Print Spooler",
             "pass_if_start_pending": None, "restart_if_stopped": "true", "alert_severity": ""},
            {"check_type": "bogus"}, {"name": "No type"},
            {"check_type": "memory", "error_threshold": 100, "warning_threshold": -1, "fails_b4_alert": "x",
             "alert_severity": None, "script_args": [1, None, "x" * 256], "success_return_codes": [-1, None],
             "info_return_codes": "1", "event_id": 2147483648, "disk": "ABC", "email_alert": None, "log_name": "Other",
             "overridden_by_policy": "maybe", "pass_if_start_pending": "maybe", "script": True, "policy": "x"},
        ]
        for body in agent_checks:
            compare("POST", "/checks/", {"agent": WIN, **body})
        for body in [{"policy": 91, "check_type": "memory", "warning_threshold": 50, "error_threshold": 80},
                     {"policy": 91, "check_type": "diskspace", "disk": "C:", "warning_threshold": 50, "error_threshold": 10},
                     {"policy": 92, "check_type": "cpuload", "warning_threshold": 50, "error_threshold": 80},
                     {"policy": None, "check_type": "memory", "warning_threshold": 50, "error_threshold": 80},
                     {"policy": 999, "check_type": "memory"}, {"check_type": "winsvc", "svc_name": "x"},
                     {"agent": LNX, "check_type": "diskspace", "disk": "/", "warning_threshold": 20, "error_threshold": 10},
                     {"agent": "unknown-agent-0000000000000", "check_type": "memory"}, {"agent": None, "check_type": "memory"},
                     {"agent": 12345, "check_type": "memory"}, {"agent": WIN, "policy": 91, "check_type": "ping", "ip": "192.0.2.9"},
                     {}, None, [1], "text"]:
            compare("POST", "/checks/", body)

        # Check edits: non-editable fields are dropped; no object validation.
        for path, body in [("/checks/91/", {"warning_threshold": 25}), ("/checks/91/", {}),
                           ("/checks/91/", {"check_type": "ping", "overridden_by_policy": True, "created_by": "x", "modified_by": "y", "name": "  spaced  "}),
                           ("/checks/91/", {"disk": "C", "warning_threshold": 5, "error_threshold": 50}),
                           ("/checks/91/", {"error_threshold": 100, "script": 999, "agent": None}),
                           ("/checks/91/", {"agent": None, "policy": 92}), ("/checks/91/", {"agent": 92}),
                           ("/checks/96/", {"event_id_is_wildcard": True, "event_id": 5}),
                           ("/checks/96/", {"event_id_is_wildcard": "", "event_id": 5}),
                           ("/checks/93/", {"warning_threshold": 75}), ("/checks/98/", {"svc_display_name": "Renamed"}),
                           ("/checks/95/", {"script": None}), ("/checks/999/", {}), ("/checks/91/", [1]), ("/checks/91/", "text")]:
            compare("PUT", path, body)
        safer("PUT", "/checks/91/", {"agent": 93})

        # Check deletion cascades alerts/results and detaches assigned tasks.
        for path in ["/checks/91/", "/checks/93/", "/checks/95/", "/checks/999/"]:
            compare("DELETE", path)

        # Task creation: TaskSerializer, validate_actions and validate().
        future, past = "2030-01-02T03:04:05.123456Z", "2001-01-01T00:00:00Z"
        task_bodies = [
            {"agent": WIN, "name": "Win", "task_type": "manual", "actions": cmd},
            {"agent": LNX, "name": "Lnx", "task_type": "manual", "actions": cmd, "task_supported_platforms": ["linux"]},
            {"agent": WIN, "name": "Onboard", "task_type": "onboarding", "actions": cmd},
            {"agent": LNX, "name": "Onboard", "task_type": "onboarding", "actions": cmd},
            {"agent": OLD, "name": "Onboard", "task_type": "onboarding", "actions": cmd},
            {"agent": BAD, "name": "Onboard", "task_type": "onboarding", "actions": cmd},
            {"agent": BAD, "name": "Manual", "task_type": "manual", "actions": cmd},
            {"agent": WIN, "name": "No type", "actions": cmd}, {"name": "No type", "actions": cmd},
            {"agent": "unknown-agent-0000000000000", "name": "x", "task_type": "manual", "actions": cmd},
            {"policy": 91, "name": "Policy daily", "task_type": "daily", "run_time_date": future, "daily_interval": 2,
             "actions": cmd, "custom_field": 91, "collector_all_output": "yes", "win_task_name": "Custom_Name",
             "task_repetition_interval": "5M", "task_repetition_duration": "1D", "expire_date": "2031-01-01T00:00"},
            {"policy": 91, "name": "Daily", "task_type": "daily", "run_time_date": future, "actions": cmd},
            {"policy": 91, "name": "Weekly", "task_type": "weekly", "run_time_date": future, "weekly_interval": 1, "actions": cmd},
            {"policy": 91, "name": "Monthly", "task_type": "monthly", "run_time_date": future, "monthly_months_of_year": 4095,
             "monthly_days_of_month": 2147483648, "actions": cmd},
            {"policy": 91, "name": "Monthly", "task_type": "monthly", "run_time_date": future, "monthly_months_of_year": 1, "actions": cmd},
            {"policy": 91, "name": "DOW", "task_type": "monthlydow", "run_time_date": future, "monthly_months_of_year": 1,
             "monthly_weeks_of_month": 1, "actions": cmd},
            {"policy": 91, "name": "Check", "task_type": "checkfailure", "actions": cmd},
            {"agent": WIN, "name": "Check", "task_type": "checkfailure", "assigned_check": 91, "actions": cmd},
            {"policy": 91, "name": "Once", "task_type": "runonce", "actions": cmd},
            {"policy": 91, "name": "Once", "task_type": "runonce", "run_time_date": None, "actions": cmd},
            {"policy": 91, "name": "Expired", "task_type": "manual", "expire_date": past, "actions": cmd},
            {"policy": 91, "task_type": "manual", "actions": cmd},
            {"policy": 91, "name": "", "task_type": "manual", "actions": []},
            {"policy": 91, "name": "x", "task_type": "manual", "actions": None},
            {"policy": 91, "name": "x", "task_type": "manual", "actions": [{"type": "script"}]},
            {"policy": 91, "name": "x", "task_type": "manual", "actions": [{"type": "script", "script": 91, "script_args": []}]},
            {"policy": 91, "name": "x", "task_type": "manual", "actions": [{"type": "cmd", "timeout": 5}]},
            {"policy": 91, "name": "x", "task_type": "manual", "actions": [{"command": "x"}]},
            {"policy": 91, "name": "x", "task_type": "manual", "actions": [{"type": "other"}]},
            {"policy": 91, "name": "x", "task_type": "manual", "actions": "abc"},
            {"policy": 91, "name": "x", "task_type": "manual", "actions": {"abc": 1}},
            {"policy": 91, "name": "x", "task_type": "manual", "actions": {"type": 1}},
            {"policy": 91, "name": "x", "task_type": "manual", "actions": [1]},
            {"policy": 91, "name": "x", "task_type": "manual", "actions": ["ab"]},
            {"policy": 91, "name": "x", "task_type": "manual", "actions": [["type"]]},
            {"policy": 91, "name": "x", "task_type": "manual", "actions": 0},
            {"policy": 91, "name": "x", "task_type": "manual", "actions": 5},
            {"policy": 91, "name": "x", "task_type": "bogus", "actions": cmd, "win_task_name": "ckt-daily",
             "task_supported_platforms": [], "daily_interval": 0, "weekly_interval": 53, "alert_severity": None,
             "custom_field": 999, "assigned_check": "x", "task_instance_policy": -1, "run_time_date": "tomorrow",
             "enabled": None, "random_task_delay": "12345678901", "monthly_days_of_month": -1},
            {"policy": 91, "name": "x", "task_type": "manual", "actions": cmd, "task_supported_platforms": ["bogus", None]},
            {"policy": 91, "name": "x", "task_type": "manual", "actions": cmd, "task_supported_platforms": None},
            {}, None, [1], "text",
        ]
        for body in task_bodies:
            compare("POST", "/tasks/", body)

        # Task edits: schedule fields need task_type; trigger fields resync Windows.
        for path, body in [("/tasks/91/", {"name": "Renamed"}), ("/tasks/91/", {}),
                           ("/tasks/91/", {"enabled": False}), ("/tasks/91/", {"daily_interval": 3, "assigned_check": None}),
                           ("/tasks/91/", {"task_type": "daily", "run_time_date": future, "daily_interval": 3}),
                           ("/tasks/91/", {"task_type": "daily", "daily_interval": 3}),
                           ("/tasks/91/", {"task_type": "manual", "run_time_date": future, "expire_date": past}),
                           ("/tasks/91/", {"created_by": "Custom", "modified_by": "other", "continue_on_error": False}),
                           ("/tasks/91/", {"win_task_name": "ckt-weekly"}), ("/tasks/91/", {"win_task_name": "ckt-daily"}),
                           ("/tasks/91/", {"actions": []}), ("/tasks/91/", {"actions": [1]}),
                           ("/tasks/91/", {"random_task_delay": "5M"}), ("/tasks/91/", {"task_instance_policy": 2}),
                           ("/tasks/91/", {"agent": None, "policy": 92}),
                           ("/tasks/93/", {"enabled": False}), ("/tasks/93/", {"name": "Weekly renamed"}),
                           ("/tasks/94/", {"remove_if_not_scheduled": True}),
                           ("/tasks/92/", {"enabled": False}), ("/tasks/999/", {}),
                           ("/tasks/91/", [1]), ("/tasks/91/", "text")]:
            compare("PUT", path, body)
        safer("PUT", "/tasks/91/", {"agent": 93})

        # Deletion: Windows waits for sync, POSIX is immediate, policy is audited.
        for path in ["/tasks/91/", "/tasks/92/", "/tasks/93/", "/tasks/94/", "/tasks/999/"]:
            compare("DELETE", path)
        setup()
        TaskResult.objects.filter(pk=91).delete()
        baseline = state()
        assert go_request("DELETE", "/tasks/91/")[0] == 200
        rows = list(TaskResult.objects.filter(task_id=91).values_list("agent_id", "sync_status", "execution_time", "status"))
        assert rows == [(91, "pendingdeletion", "0.0000", "pending")], rows
        count += 1

        # Audit failure rolls back the whole mutation, including cascades.
        for method, path, data in [("DELETE", "/checks/91/", None), ("POST", "/tasks/", task_bodies[0]),
                                   ("PUT", "/tasks/93/", {"enabled": False})]:
            setup()
            baseline = without_tokens(state())
            with connection.cursor() as cursor:
                cursor.execute("CREATE FUNCTION ckt_fail_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'fixture failure'; END $$")
                cursor.execute("CREATE TRIGGER ckt_fail_audit BEFORE INSERT ON logs_auditlog FOR EACH ROW EXECUTE FUNCTION ckt_fail_audit()")
            try:
                actual = go_request(method, path, data)
                current = without_tokens(state())
                current["cache"] = baseline["cache"]  # cache deletion is not transactional, as in Django
                assert actual[0] == 500 and current == baseline, (method, path, actual)
            finally:
                with connection.cursor() as cursor:
                    cursor.execute("DROP TRIGGER ckt_fail_audit ON logs_auditlog")
                    cursor.execute("DROP FUNCTION ckt_fail_audit()")
            count += 1
        print(f"Check/task write contracts: {count} cases passed")
        return count
    finally:
        cleanup()
        seed()
        for key in cache_keys:
            real_cache.delete(key)
