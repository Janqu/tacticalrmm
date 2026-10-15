"""Automation policy and alert template writes: serializer, audit, cascade,
copyId, agent alert-template recache, Django cache and policy-task run contracts."""
import hashlib
import json
from contextlib import ExitStack
from datetime import datetime, timezone
from unittest.mock import patch


def run(seed, go_request, snapshot, redis_url):
    from accounts.models import Role
    from agents.models import Agent
    from alerts.models import Alert, AlertTemplate, MatrixChannel, MatrixDelivery
    from alerts.tasks import cache_agents_alert_template
    from automation.models import Policy
    from autotasks.models import AutomatedTask, TaskResult
    from checks.models import Check, CheckResult
    from clients.models import Client, Site
    from core.models import CoreSettings, URLAction
    from django.core.cache import cache
    from django.core.management.color import no_style
    from django.db import connection
    from logs.models import AuditLog
    from rest_framework.test import APIClient
    from scripts.models import Script
    from tacticalrmm.cache import TacticalRedisCache
    from tacticalrmm.middleware import request_local
    from winupdate.models import WinUpdatePolicy

    fixed = datetime(2024, 1, 2, 3, 4, 5, 123400, tzinfo=timezone.utc)
    real_cache = TacticalRedisCache(redis_url, {})
    cache_keys = ["core_settings", "site_workstation_1", "site_server_1", "agent_x", "agent_x_checks",
                  "site_1_checks", "site_1_tasks", "role_keep", "throttle_keep"]
    fixture_names = set()

    def scrub(value):
        if isinstance(value, dict):
            out = {}
            for key, item in value.items():
                if key in {"created_time", "modified_time", "entry_time"} and item not in (None, fixed, "2024-01-02T03:04:05.123400Z"):
                    item = "current timestamp"
                elif key == "win_task_name" and item not in fixture_names:
                    item = "generated"
                out[key] = scrub(item)
            return out
        if isinstance(value, list):
            return [scrub(item) for item in value]
        return value

    def m2m(model, field):
        through = getattr(model, field).through
        owner = model._meta.model_name + "_id"
        target = [f.attname for f in through._meta.concrete_fields if f.attname not in ("id", owner)][0]
        return sorted(through.objects.values_list(owner, target))

    def state():
        out = {}
        for model in [Policy, AlertTemplate, Check, AutomatedTask, CheckResult, TaskResult, Alert, MatrixDelivery, WinUpdatePolicy]:
            out[model._meta.db_table] = scrub(list(model.objects.order_by("id").values()))
        for model, fields in [(Policy, ["excluded_sites", "excluded_clients", "excluded_agents"]),
                              (AlertTemplate, ["matrix_channels", "excluded_sites", "excluded_clients", "excluded_agents"])]:
            for field in fields:
                out[model._meta.db_table + "." + field] = m2m(model, field)
        out["agents"] = list(Agent.objects.order_by("id").values("id", "policy_id", "alert_template_id"))
        out["clients"] = list(Client.objects.order_by("id").values("id", "workstation_policy_id", "server_policy_id", "alert_template_id"))
        out["sites"] = list(Site.objects.order_by("id").values("id", "workstation_policy_id", "server_policy_id", "alert_template_id"))
        out["core"] = list(CoreSettings.objects.values("workstation_policy_id", "server_policy_id", "alert_template_id"))
        base = snapshot()
        base["audit"] = scrub(base["audit"])
        out["base"] = {k: v for k, v in base.items() if k != "tokens"}
        out["cache"] = [real_cache.get(key) for key in cache_keys]
        return out

    def cleanup():
        Alert.objects.all().delete()
        TaskResult.objects.all().delete()
        CheckResult.objects.all().delete()
        AutomatedTask.objects.all().delete()
        Check.objects.all().delete()
        WinUpdatePolicy.objects.all().delete()
        Agent.objects.all().delete()
        CoreSettings.objects.update(workstation_policy=None, server_policy=None, alert_template=None)
        Policy.objects.all().delete()
        AlertTemplate.objects.all().delete()
        MatrixChannel.objects.all().delete()
        Script.objects.all().delete()
        URLAction.objects.all().delete()

    def setup(perms=None, core=False):
        cleanup()
        seed()
        role = {"can_manage_automation_policies": True, "can_list_automation_policies": True,
                "can_manage_alerttemplates": True, "can_run_server_scripts": False}
        role.update(perms or {})
        Role.objects.filter(pk=1).update(**role)
        Client.objects.bulk_create([Client(id=91, name="Other")])
        Site.objects.bulk_create([Site(id=91, client_id=91, name="Beta"), Site(id=92, client_id=1, name="Alpha")])
        Script.objects.bulk_create([Script(id=91, name="Check script")])
        URLAction.objects.bulk_create([URLAction(id=91, name="Hook", pattern="https://example.test")])
        MatrixChannel.objects.bulk_create([MatrixChannel(id=91, name="Ops", homeserver="https://m.example.test", room_id="!r", token_key="k"),
                                           MatrixChannel(id=92, name="Dev", homeserver="https://m.example.test", room_id="!d", token_key="k")])
        AlertTemplate.objects.bulk_create([
            AlertTemplate(id=91, name="Template A", action_id=91, email_recipients=["a@example.test"]),
            AlertTemplate(id=92, name="Template B", action_type="server", is_active=True),
            AlertTemplate(id=93, name="Inactive", is_active=False),
        ])
        AlertTemplate.matrix_channels.through.objects.create(alerttemplate_id=91, matrixchannel_id=91)
        AlertTemplate.excluded_sites.through.objects.create(alerttemplate_id=92, site_id=92)
        Policy.objects.bulk_create([Policy(id=91, name="Policy", desc="d", active=True, alert_template_id=91),
                                    Policy(id=92, name="Second", active=True, enforced=True),
                                    Policy(id=93, name="Empty")])
        Policy.excluded_sites.through.objects.create(policy_id=91, site_id=92)
        Policy.excluded_sites.through.objects.create(policy_id=91, site_id=91)
        Client.objects.filter(pk=1).update(workstation_policy_id=91, alert_template_id=92)
        Site.objects.filter(pk=91).update(server_policy_id=92)
        Agent.objects.bulk_create([
            Agent(id=91, agent_id="policy-alert-agent-one-0001", hostname="one", site_id=1, monitoring_type="workstation", plat="windows"),
            Agent(id=92, agent_id="policy-alert-agent-two-0002", hostname="two", site_id=91, monitoring_type="server", plat="windows"),
            Agent(id=93, agent_id="policy-alert-agent-three-003", hostname="three", site_id=92, monitoring_type="workstation", plat="linux"),
        ])
        Policy.excluded_agents.through.objects.create(policy_id=92, agent_id=93)
        Check.objects.bulk_create([
            Check(id=91, policy_id=91, check_type="diskspace", disk="C:", warning_threshold=20, error_threshold=10, fails_b4_alert=3),
            Check(id=92, policy_id=91, check_type="script", script_id=91, script_args=["-a", "b"], success_return_codes=[0, 3], env_vars=["X=1"], timeout=30),
            Check(id=93, policy_id=91, check_type="ping", name="gw", ip="10.0.0.1", alert_severity="error"),
            Check(id=94, agent_id=91, check_type="memory"),
        ])
        fixture_names.update({"TacticalRMM_fixture_one", "TacticalRMM_fixture_two", "TacticalRMM_fixture_three"})
        AutomatedTask.objects.bulk_create([
            AutomatedTask(id=91, policy_id=91, assigned_check_id=92, name="Remediate", win_task_name="TacticalRMM_fixture_one",
                          task_type="checkfailure", actions=[{"type": "cmd", "command": "echo", "shell": "cmd", "timeout": 30}]),
            AutomatedTask(id=92, policy_id=91, name="Nightly", win_task_name="TacticalRMM_fixture_two", task_type="daily",
                          run_time_date=fixed, daily_interval=2, task_supported_platforms=["windows", "linux"], enabled=False),
            AutomatedTask(id=93, agent_id=91, assigned_check_id=93, name="Agent task", win_task_name="TacticalRMM_fixture_three"),
        ])
        CheckResult.objects.bulk_create([CheckResult(id=91, assigned_check_id=91, agent_id=91), CheckResult(id=92, assigned_check_id=94, agent_id=91)])
        TaskResult.objects.bulk_create([TaskResult(id=91, task_id=92, agent_id=91), TaskResult(id=92, task_id=93, agent_id=91)])
        Alert.objects.bulk_create([Alert(id=91, assigned_check_id=91, agent_id=91, alert_type="check"),
                                   Alert(id=92, assigned_task_id=92, agent_id=91, alert_type="task"),
                                   Alert(id=93, assigned_check_id=94, agent_id=91, alert_type="check")])
        MatrixDelivery.objects.bulk_create([MatrixDelivery(id=91, channel_id=91, alert_id=91, body="x", event="failure:error",
                                                           transaction_id="00000000-0000-0000-0000-000000000091")])
        WinUpdatePolicy.objects.bulk_create([WinUpdatePolicy(id=91, policy_id=91)])
        Alert.objects.update(alert_time=fixed)
        if core:
            CoreSettings.objects.update(workstation_policy_id=91, server_policy_id=92, alert_template_id=93)
        for model in [Policy, AlertTemplate, Check, AutomatedTask, WinUpdatePolicy]:
            model.objects.update(created_time=fixed, modified_time=fixed)
        with connection.cursor() as cursor:
            for sql in connection.ops.sequence_reset_sql(no_style(), [Policy, AlertTemplate, Check, AutomatedTask, TaskResult,
                                                                       CheckResult, Alert, WinUpdatePolicy, MatrixChannel]):
                cursor.execute(sql)
            throughs = [f.remote_field.through for model in [Policy, AlertTemplate] for f in model._meta.many_to_many]
            for sql in connection.ops.sequence_reset_sql(no_style(), throughs):
                cursor.execute(sql)
        cache.clear()
        request_local.username = None
        cache_agents_alert_template()
        AuditLog.objects.all().delete()
        for key in cache_keys:
            real_cache.set(key, "retained")

    count = 0

    def diff(expected, actual):
        out = {}
        for key in expected:
            if expected[key] != actual.get(key):
                if isinstance(expected[key], dict):
                    out[key] = diff(expected[key], actual[key])
                elif isinstance(expected[key], list) and len(expected[key]) == len(actual[key]):
                    out[key] = [(e, a) for e, a in zip(expected[key], actual[key]) if e != a]
                else:
                    out[key] = (expected[key], actual.get(key))
        out["m2m"] = {k: (expected[k], actual[k]) for k in expected if "." in k}
        return json.dumps(out, default=str)[:6000]

    def django(method, path, data, user):
        client = APIClient(raise_request_exception=False)
        client.credentials(HTTP_AUTHORIZATION="Token " + hashlib.sha256(f"contract-user-{user}".encode()).hexdigest())
        with ExitStack() as stack:
            for target in ("automation.models.cache", "checks.models.cache", "autotasks.models.cache"):
                stack.enter_context(patch(target, real_cache))
            recache = stack.enter_context(patch("alerts.tasks.cache_agents_alert_template.delay"))
            stack.enter_context(patch("celery.app.task.Task.apply_async"))
            response = client.generic(method, path, json.dumps(data) if data is not None else "", content_type="application/json")
        if recache.called:
            # The Celery worker has no request user; it reads fresh core settings.
            request_local.username = None
            cache.clear()
            cache_agents_alert_template()
        body = json.loads(response.content) if response.content and response.status_code < 500 else None
        return response.status_code, body

    def compare(method, path, data=None, user=1, perms=None, core=False, safer=None):
        nonlocal count
        setup(perms, core)
        expected = django(method, path, data, user)
        expected_state = state()
        setup(perms, core)
        baseline = state()
        actual = go_request(method, path, data, user_id=user)
        if safer is not None:
            # Deliberate difference: Django 500s after a partial write; Go rejects atomically.
            assert expected[0] == 500 and actual[0] == safer, (method, path, data, expected, actual)
            assert state() == baseline, (method, path, data, "rejected request changed state")
        else:
            assert actual == expected, (method, path, data, expected, actual)
            got = state()
            assert got == expected_state, (method, path, data, "state mismatch", diff(expected_state, got))
        count += 1

    policies, templates = "/automation/policies/", "/alerts/templates/"
    try:
        for user, perms in [(1, None), (2, None), (2, {"can_manage_automation_policies": False}), (3, None), (4, None), (5, None), (6, None)]:
            compare("POST", policies, {"name": "Perm"}, user, perms)
            compare("PUT", policies + "91/", {"desc": "perm"}, user, perms)
            compare("DELETE", policies + "93/", None, user, perms)
        for data in [
            {}, {"name": "New"}, {"name": "  New  ", "desc": None, "active": "yes", "enforced": 1, "alert_template": 92,
                                  "excluded_sites": [91, 92], "excluded_clients": [1], "excluded_agents": [91],
                                  "created_by": "Custom", "modified_by": "x", "id": 5, "created_time": "bad"},
            {"name": "Policy"}, {"name": ""}, {"name": None}, {"name": "x" * 256}, {"desc": "x" * 256},
            {"name": "Bad", "alert_template": 999}, {"name": "Bad", "alert_template": "a"}, {"name": "Bad", "excluded_sites": [999]},
            {"name": "Bad", "excluded_sites": "1"}, {"name": "Bad", "excluded_agents": [None]}, {"name": "Bad", "active": None},
            {"name": "Copy", "copyId": 91}, {"name": "Copy", "copyId": "92"}, {"name": "Copy", "copyId": 93, "active": True},
        ]:
            compare("POST", policies, data)
        compare("POST", policies, {"name": "Copy", "copyId": 999}, safer=400)
        compare("POST", policies, {"name": "Copy", "copyId": None}, safer=400)
        for data in [
            {}, {"desc": "changed"}, {"name": "Policy"}, {"name": "Second"}, {"active": False}, {"enforced": True},
            {"alert_template": 92}, {"alert_template": None}, {"alert_template": 93, "active": False},
            {"excluded_sites": []}, {"excluded_sites": [91], "excluded_agents": [91, 92]},
            {"excluded_clients": [1], "desc": "both"}, {"created_by": None, "modified_by": None},
            {"name": None}, {"alert_template": 999}, {"excluded_clients": [999]},
        ]:
            compare("PUT", policies + "91/", data)
        compare("PUT", policies + "92/", {"active": False})
        compare("PUT", policies + "91/", {"active": False}, core=True)
        compare("PUT", policies + "999/", {"desc": "x"})
        for pk in (91, 92, 93, 999):
            compare("DELETE", policies + f"{pk}/")
        compare("DELETE", policies + "91/", core=True)

        for user, perms in [(1, None), (2, None), (2, {"can_manage_alerttemplates": False}), (3, None), (5, None), (6, None)]:
            compare("POST", templates, {"name": "Perm"}, user, perms)
            compare("PUT", templates + "91/", {"name": "Perm"}, user, perms)
            compare("DELETE", templates + "93/", None, user, perms)
        for user, perms in [(2, None), (2, {"can_run_server_scripts": True})]:
            compare("POST", templates, {"name": "Server", "action_type": "server"}, user, perms)
            compare("POST", templates, {"name": "Server", "resolved_action_type": "server"}, user, perms)
            compare("PUT", templates + "91/", {"resolved_action_type": "server"}, user, perms)
            compare("PUT", templates + "92/", {"name": "Server stays"}, user, perms)
            compare("PUT", templates + "92/", {"action_type": "script"}, user, perms)
            compare("PUT", templates + "999/", {"action_type": "server"}, user, perms)
        for data in [
            {}, {"name": "New"},
            {"name": " Full ", "is_active": False, "action_type": "rest", "action_rest": 91, "action_args": ["a", None, " b "],
             "action_env_vars": ["K=V"], "action_timeout": "30", "resolved_action": 91, "resolved_action_args": None,
             "resolved_action_env_vars": None, "resolved_action_timeout": 0, "email_recipients": ["x@example.test", ""],
             "text_recipients": None, "email_from": "from@example.test", "agent_always_email": None, "agent_periodic_alert_days": None,
             "check_email_alert_severity": ["error", "", "info"], "task_dashboard_alert_severity": [], "check_periodic_alert_days": 2,
             "exclude_workstations": None, "exclude_servers": True, "matrix_channels": [92, 91], "excluded_sites": [91, 92],
             "excluded_clients": [91], "excluded_agents": [93], "created_by": "Custom"},
            {"name": ""}, {"name": None}, {"name": "x" * 101}, {"action_type": "bad"}, {"action_timeout": -1},
            {"action_timeout": None}, {"action_args": "x"}, {"action_args": [{}]}, {"email_recipients": [None, "x" * 101]},
            {"email_from": "nope"}, {"check_email_alert_severity": None}, {"task_text_alert_severity": ["bad", None]},
            {"agent_periodic_alert_days": 2147483648}, {"action": 999, "action_rest": "x"}, {"matrix_channels": [999]},
            {"excluded_agents": {}}, {"is_active": None},
        ]:
            compare("POST", templates, data)
        for data in [
            {}, {"name": "Template A"}, {"is_active": False}, {"exclude_workstations": True}, {"matrix_channels": []},
            {"excluded_sites": [1], "name": "Renamed"}, {"excluded_agents": [91]}, {"email_recipients": None, "action": None},
            {"created_by": None}, {"name": None}, {"action_timeout": "x"},
        ]:
            compare("PUT", templates + "91/", data)
        compare("PUT", templates + "93/", {"is_active": True}, core=True)
        for pk in (91, 92, 93, 999):
            compare("DELETE", templates + f"{pk}/")
        compare("DELETE", templates + "93/", core=True)

        # Policy task run without NATS: Django always answers success; Go only
        # does so when there is nothing to run, otherwise 501 without writes.
        for path, user, perms in [("/automation/tasks/999/run/", 1, None), ("/automation/tasks/93/run/", 1, None),
                                  ("/automation/tasks/92/run/", 2, {"can_manage_automation_policies": False}),
                                  ("/automation/tasks/92/status/", 3, None)]:
            compare("POST", path, None, user, perms)
        setup()
        baseline = state()
        actual = go_request("POST", "/automation/tasks/92/run/", None)
        assert actual == (501, {"detail": "Agent messaging is not configured."}) or actual[0] == 501, actual
        assert state() == baseline, "policy task run without NATS changed state"
        count += 1

        # Late audit failures roll back the write, cascade and recache.
        for method, path, data in [("DELETE", policies + "91/", None), ("POST", policies, {"name": "Copy", "copyId": 91}),
                                   ("DELETE", templates + "91/", None), ("PUT", templates + "91/", {"name": "Late"})]:
            setup()
            baseline = state()
            with connection.cursor() as cursor:
                cursor.execute("CREATE FUNCTION policy_contract_fail_audit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'fixture failure'; END $$")
                cursor.execute("CREATE TRIGGER policy_contract_fail_audit BEFORE INSERT ON logs_auditlog FOR EACH ROW EXECUTE FUNCTION policy_contract_fail_audit()")
            try:
                actual = go_request(method, path, data)
                got = state()
                got["cache"] = baseline["cache"]  # Redis deletion is not transactional.
                assert actual[0] == 500 and got == baseline, (method, path, actual)
            finally:
                with connection.cursor() as cursor:
                    cursor.execute("DROP TRIGGER policy_contract_fail_audit ON logs_auditlog")
                    cursor.execute("DROP FUNCTION policy_contract_fail_audit()")
            count += 1
        print(f"Policy/alert-template write contracts: {count} cases passed")
        return count
    finally:
        cleanup()
        seed()
        for key in cache_keys:
            real_cache.delete(key)
