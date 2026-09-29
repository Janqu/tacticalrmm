"""Manual alert creation: serializer parity, relation scope and atomic writes."""
import hashlib
import json
from datetime import datetime, timezone


def run(seed, go_request):
    from accounts.models import Role, User
    from agents.models import Agent
    from alerts.models import Alert
    from alerts.signals import push_new_alert
    from autotasks.models import AutomatedTask
    from checks.models import Check
    from clients.models import Client, Site
    from django.db import connection
    from django.db.models.signals import post_save
    from rest_framework.test import APIClient

    def setup(scope="all"):
        Alert.objects.all().delete()
        Agent.objects.all().delete()
        seed()
        Client.objects.bulk_create([Client(id=51, name="Other")])
        Site.objects.bulk_create([Site(id=51, name="Other", client_id=51)])
        Agent.objects.bulk_create([
            Agent(id=51, hostname="Allowed", agent_id="go-alert-create-agent-001", site_id=1),
            Agent(id=52, hostname="Forbidden", agent_id="go-alert-create-agent-002", site_id=51),
        ])
        Check.objects.bulk_create([Check(id=51, agent_id=51), Check(id=52, agent_id=52)])
        AutomatedTask.objects.bulk_create([
            AutomatedTask(id=51, name="Allowed", agent_id=51),
            AutomatedTask(id=52, name="Forbidden", agent_id=52),
        ])
        Role.objects.filter(pk=1).update(can_manage_alerts=scope != "denied", can_list_alerts=True)
        role = Role.objects.get(pk=1)
        role.can_view_clients.clear()
        role.can_view_sites.clear()
        if scope == "site":
            role.can_view_sites.add(1)
        elif scope == "client":
            role.can_view_clients.add(1)
        if scope == "installer":
            User.objects.filter(pk=6).update(role_id=1)

    def state():
        rows = list(Alert.objects.order_by("id").values())
        for row in rows:
            row.pop("id")
            timestamp = row["alert_time"]
            assert abs((datetime.now(timezone.utc) - timestamp).total_seconds()) < 20
            row["alert_time"] = "now"
        return rows

    def compare(body, scope="all", uid=1, deviation=None):
        setup(scope)
        client = APIClient(raise_request_exception=False)
        client.credentials(HTTP_AUTHORIZATION="Token " + hashlib.sha256(f"contract-user-{uid}".encode()).hexdigest())
        response = client.post("/alerts/", body, format="json")
        expected = (response.status_code, json.loads(response.content) if response.status_code < 500 else None)
        expected_state = state()
        setup(scope)
        actual = go_request("POST", "/alerts/", body, user_id=uid)
        if deviation:
            assert actual[0] == deviation and state() == [], (scope, uid, body, actual, state())
        else:
            assert actual == expected, (scope, uid, body, expected, actual)
            assert state() == expected_state, (body, expected_state, state())

    count = 0
    # The Python signal dereferences agent.client for agentless alerts, failing
    # after insertion. Isolate serializer contracts from that bug and external
    # Firebase I/O. Native HTTP/outbox integration is covered by TestPushDeliveryQueue/CreateAlertHTTPPush.
    disconnected = post_save.disconnect(push_new_alert, sender=Alert)
    try:
        for body in [
            {}, {"agent": 51, "alert_type": "custom", "severity": "error", "message": "  Grüße  "},
            {"agent": "51", "message": 42, "hidden": "false"},
            {"agent": None, "assigned_check": "", "assigned_task": None, "message": None},
            {"agent": 51, "assigned_check": 51, "assigned_task": 51, "alert_type": "task"},
            {"resolved": "true", "snoozed": 0, "hidden": True},
            {"id": 999, "alert_time": "bad", "hostname": "ignored", "agent_id": "ignored", "client": "ignored", "unknown": []},
            {"type": "resolve"}, {"type": "snooze", "snooze_days": 30}, {"type": "unsupported"},
            {"action_stdout": " x ", "action_stderr": "", "action_execution_time": "1.00", "action_retcode": -9223372036854775808},
            {"resolved_action_stdout": None, "resolved_action_stderr": "y", "resolved_action_execution_time": 1.2, "resolved_action_retcode": "9223372036854775807"},
            {"action_retcode": " -3.0 ", "resolved_action_retcode": 2.0},
            {"email_sent": "2024-01-02T03:04:05.123400Z", "resolved_email_sent": None,
             "sms_sent": "2024-01-02T05:04:05.123400+02:00", "resolved_sms_sent": "2024-01-02",
             "action_run": "2024-01-02T03:04:05", "resolved_action_run": None,
             "resolved_on": "2024-01-02T03:04:05Z", "snooze_until": None},
            {"severity": "bad", "resolved": None, "message": []},
            {"message": "bad\x00", "agent": 999, "assigned_task": False},
            {"agent": [], "assigned_check": {}, "assigned_task": "abc"},
            {"action_retcode": 9223372036854775808, "resolved_action_retcode": -9223372036854775809},
            {"action_retcode": 1.5, "action_execution_time": "a" * 101},
            {"action_run": "bad", "snooze_until": False},
        ]:
            compare(body)
            count += 1
        for scope, uid in [("all", 2), ("site", 2), ("client", 2), ("denied", 2),
                           ("all", 3), ("all", 4), ("all", 5), ("installer", 6)]:
            for body in ({"agent": 51, "message": "Scoped"}, {"hidden": True}):
                compare(body, scope, uid, deviation=403 if scope == "installer" and body.get("agent") else None)
                count += 1
        for scope in ("site", "client"):
            for body in ({"agent": 52}, {"agent": 51, "assigned_check": 52}, {"agent": 51, "assigned_task": 52}):
                compare(body, scope, 2, deviation=403)
                count += 1
        setup()
        with connection.cursor() as cursor:
            cursor.execute("ALTER TABLE alerts_alert ADD CONSTRAINT go_alert_create_failure CHECK (message <> 'reject-create') NOT VALID")
        try:
            response = go_request("POST", "/alerts/", {"agent": 51, "message": "reject-create"})
            assert response[0] == 500 and state() == [], response
            count += 1
        finally:
            with connection.cursor() as cursor:
                cursor.execute("ALTER TABLE alerts_alert DROP CONSTRAINT go_alert_create_failure")
        print(f"Alert create contracts: {count} comparisons passed")
        return count
    finally:
        if disconnected:
            post_save.connect(push_new_alert, sender=Alert)
        Alert.objects.all().delete()
        Agent.objects.all().delete()
        seed()
