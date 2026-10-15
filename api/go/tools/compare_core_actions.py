#!/usr/bin/env python3
"""Schedules, URL-action run/test, web-terminal, cache, SMS and server-script
guard contracts against Django.

Outbound URL-action tests hit a loopback HTTP server only; SMS cases stop
before any Twilio request; server-script cases never reach execution in
Django (feature disabled / missing shebang). Go-only assertions cover the
places where Go deliberately differs (documented in each assertion).

Standalone: same arguments as compare_django.py, e.g.
  ../tacticalrmm/.venv/bin/python tools/compare_core_actions.py \
    --dsn postgresql://postgres:trmm-test-only@127.0.0.1:55439/trmm_go_test \
    --go-binary /tmp/tacticalrmm-go-api
"""

import hashlib
import http.server
import json
import re
import socket
import sys
import threading
import types
from unittest.mock import patch
from pathlib import Path

TIME = re.compile(r"^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d{6})?Z$")
AGENT, OTHER = "agent-core-actions-a", "agent-core-actions-b"


def stamp(value):
    if isinstance(value, dict):
        return {k: "timestamp" if k in ("created_time", "modified_time") and isinstance(v, str) and TIME.match(v)
                else stamp(v) for k, v in value.items()}
    if isinstance(value, list):
        return [stamp(v) for v in value]
    return value


def run(seed, go_request, snapshot):
    from accounts.models import Role
    from agents.models import Agent
    from clients.models import Client, ClientCustomField, Site
    from core.models import CoreSettings, CustomField, GlobalKVStore, Schedule, URLAction
    from django.db import connection
    from logs.models import AuditLog
    from rest_framework.test import APIClient

    received = []

    class Hook(http.server.BaseHTTPRequestHandler):
        def handle_one(self):
            length = int(self.headers.get("Content-Length") or 0)
            body = self.rfile.read(length).decode() if length else ""
            received.append((self.command, self.path, self.headers.get("X-Test"), body))
            reply = f"{self.command} {self.path} {body}".encode()
            self.send_response(200)
            self.send_header("Content-Length", str(len(reply)))
            self.end_headers()
            self.wfile.write(reply)

        do_GET = do_POST = do_PUT = do_PATCH = do_DELETE = handle_one

        def log_message(self, *args):
            pass

    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Hook)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    hook = f"http://127.0.0.1:{server.server_address[1]}"
    with socket.socket() as probe:
        probe.bind(("127.0.0.1", 0))
        refused = f"http://127.0.0.1:{probe.getsockname()[1]}/gone"

    def setup(scenario):
        with connection.cursor() as cursor:
            cursor.execute("DROP TABLE IF EXISTS contract_schedule_ref")
        Agent.objects.all().delete()
        seed()
        Schedule.objects.all().delete()
        URLAction.objects.all().delete()
        GlobalKVStore.objects.all().delete()
        CustomField.objects.all().delete()
        Client.objects.bulk_create([Client(id=31, name="Kunde ü"), Client(id=32, name="Other")])
        Site.objects.bulk_create([Site(id=31, name="Main site", client_id=31), Site(id=32, name="B", client_id=32)])
        Agent.objects.bulk_create([Agent(id=31, agent_id=AGENT, hostname="Host ü", site_id=31, needs_reboot=True),
                                   Agent(id=32, agent_id=OTHER, hostname="other", site_id=32)])
        field = CustomField.objects.create(id=31, model="client", name="Contract", type="text")
        ClientCustomField.objects.create(client_id=31, field=field, string_value="C-1")
        GlobalKVStore.objects.bulk_create([GlobalKVStore(id=31, name="k1", value="v w")])
        URLAction.objects.bulk_create([
            URLAction(id=31, name="Agent", pattern="https://x/{{agent.hostname}}/{{client.Contract}}/{{ site.name }}"
                      "?g={{global.k1}}&m={{global.missing}}&r={{agent.needs_reboot}}&d={{agent.description}}"),
            URLAction(id=32, name="Site", pattern="https://x/{{client.name}}/{{site.name}}/%7e%zz"),
            URLAction(id=33, name="Client", pattern="https://x/{{client.name}}/{{ client.Contract }}"),
            URLAction(id=34, name="Unsupported", pattern="https://x/{{agent.hostname}}"),
        ])
        Schedule.objects.bulk_create([
            Schedule(id=11, name="Weekly", run_time="08:00", run_time_weekdays=[1, 3], monthly_days_of_month=[5]),
            Schedule(id=12, name="Monthly", run_time="10:00:00.25", schedule_type="monthly", monthly_type="weeks",
                     monthly_days_of_month=[1, 32], monthly_weeks_of_month=[5], monthly_months_of_year=None),
        ])
        with connection.cursor() as cursor:
            cursor.execute("SELECT setval(pg_get_serial_sequence('core_schedule', 'id'), 100, true)")
            cursor.execute("CREATE TABLE contract_schedule_ref (schedule_id integer REFERENCES core_schedule(id) "
                           "DEFERRABLE INITIALLY DEFERRED)")
            cursor.execute("INSERT INTO contract_schedule_ref VALUES (12)")
        flags = dict.fromkeys(["can_view_schedules", "can_manage_schedules", "can_run_urlactions", "can_use_webterm",
                               "can_do_server_maint", "can_edit_core_settings", "can_run_server_scripts"], False)
        if scenario == "view":
            flags |= {"can_view_schedules": True, "can_run_urlactions": True, "can_use_webterm": True}
        if scenario == "manage":
            flags |= dict.fromkeys(flags, True)
        Role.objects.filter(pk=1).update(**flags)
        core = {"enable_server_webterminal": scenario == "webterm", "enable_server_scripts": scenario == "scripts"}
        if scenario == "sms":
            core |= {"twilio_number": "+1555", "twilio_account_sid": "AC1", "twilio_auth_token": "tok", "sms_alert_recipients": []}
        CoreSettings.objects.update(**core)
        AuditLog.objects.all().delete()
        received.clear()

    def state():
        audits = []
        for entry in AuditLog.objects.order_by("id").values():
            del entry["id"]
            entry["entry_time"] = "timestamp"
            audits.append(stamp(entry))
        schedules = [{k: ("timestamp" if v is not None else None) if k in ("created_time", "modified_time")
                      else v.isoformat() if hasattr(v, "isoformat") else v for k, v in row.items()}
                     for row in Schedule.objects.order_by("id").values()]
        return {"audit": audits, "schedules": schedules, "received": list(received)}

    def django(method, path, data, user_id):
        client = APIClient()
        client.credentials(HTTP_AUTHORIZATION="Token " + hashlib.sha256(f"contract-user-{user_id}".encode()).hexdigest())
        kwargs = {} if data is None else {"data": json.dumps(data), "content_type": "application/json"}
        # The harness runs Django on LocMemCache (no delete_many_pattern); Go clears Redis.
        with patch("core.utils.clear_entire_cache"):
            response = client.generic(method, path, **kwargs)
        return response.status_code, json.loads(response.content) if response.content else None

    S, R, T = "/core/schedules/", "/core/urlaction/run/", "/core/urlaction/run/test/"
    cases = []
    for scenario, user in [("none", 2), ("view", 2), ("manage", 2), ("none", 1)]:
        cases += [(scenario, user, m, S, None) for m in ("GET", "HEAD")]
        cases += [(scenario, user, "GET", "/core/clearcache/", None), (scenario, user, "POST", "/core/webtermperms/", None)]
    cases += [("view", 2, "POST", S, {"name": "n", "run_time": "10:00"}), ("view", 2, "DELETE", S + "11/", None)]
    schedule_bodies = [
        {"name": "Daily", "run_time": "6:5", "schedule_type": "daily", "run_time_weekdays": [1]},
        {"name": "M", "run_time": "23:59:59.123", "schedule_type": "monthly", "monthly_type": "days",
         "monthly_days_of_month": [1, "32"], "run_time_weekdays": [2], "monthly_weeks_of_month": None},
        {"name": "W", "run_time": "0930", "created_by": "creator", "id": 99, "created_time": "2000-01-01T00:00:00Z"},
        {"run_time": "24:00"}, {"run_time": None}, {"run_time": 5}, {"name": "", "run_time": "10:00"},
        {"name": "x" * 256, "run_time": "10:00"}, {"run_time": "10:00", "schedule_type": "yearly", "monthly_type": "x"},
        {"run_time": "10:00", "run_time_weekdays": [1, 2, 3, 4, 5, 6, 7, 8]},
        {"run_time": "10:00", "run_time_weekdays": [-1, 40000, "x", None]},
        {"run_time": "10:00", "monthly_days_of_month": "1"}, {"run_time": "10:00", "monthly_months_of_year": {"a": 1}},
        [1],
    ]
    cases += [("manage", 1, "POST", S, body) for body in schedule_bodies]
    cases += [("manage", 1, "PUT", S + "11/", body) for body in schedule_bodies + [{}, {"name": "Weekly"}, {"run_time": "08:00:00"}]]
    cases += [("manage", 1, "PUT", S + "999/", {}), ("manage", 1, "PUT", S + "0012/", {"monthly_type": "days"}),
              ("manage", 1, "DELETE", S + "11/", None), ("manage", 1, "DELETE", S + "12/", None),
              ("manage", 1, "DELETE", S + "999/", None)]
    run_bodies = [
        {"agent_id": AGENT, "action": 31}, {"site": 31, "action": 32}, {"site": "31", "action": 32},
        {"client": 31, "action": 33}, {"agent_id": AGENT, "site": 99, "action": 33}, {"action": 31}, {},
        {"agent_id": "missing", "action": 31}, {"site": 999, "action": 32}, {"client": 31, "action": 999},
    ]
    cases += [("view", user, "PATCH", R, body) for user in (1, 2) for body in run_bodies]
    cases += [("view", 2, "PATCH", R, {"agent_id": OTHER, "action": 31}), ("view", 2, "PATCH", R, {"client": 32, "action": 33}),
              ("none", 2, "PATCH", R, {"client": 31, "action": 33})]
    base = {"pattern": hook + "/hook/{{agent.hostname}}?q={{client.name}}", "rest_body": '{"h": "{{agent.hostname}}", "n": 1.50, "p": "C:\\\\x\\y"}',
            "rest_headers": '{"X-Test": "{{client.Contract}}"}', "rest_method": "post", "run_instance_type": "agent", "run_instance_id": AGENT}
    test_bodies = [
        base, base | {"rest_method": "get"}, base | {"rest_method": "delete", "rest_headers": "null"},
        base | {"rest_method": "put", "run_instance_type": "none", "run_instance_id": None, "rest_body": "plain {{agent.hostname}}"},
        base | {"rest_method": "patch", "run_instance_type": "client", "run_instance_id": "31", "pattern": hook + "/c/{{client.Contract}}",
                "rest_body": '{"c": "{{client.name}}", "g": "{{global.k1}}"}'},
        base | {"run_instance_type": "site", "run_instance_id": 31, "pattern": hook + "/s/{{site.name}}/{{client.name}}",
                "rest_body": "[{{site.name}}]"},
        base | {"rest_headers": "not json"}, base | {"rest_headers": "[1]"}, base | {"pattern": "ftp://x/y"},
        base | {"pattern": "example.com/x"}, base | {"pattern": hook}, {}, base | {"rest_method": "GET"},
        base | {"rest_body": ""}, base | {"run_instance_type": "x"},
    ]
    cases += [("view", 1, "POST", T, body) for body in test_bodies]
    cases += [("view", 2, "POST", T, base | {"run_instance_id": OTHER}), ("none", 2, "POST", T, base)]
    cases += [("webterm", 1, "POST", "/core/webtermperms/", None)]
    cases += [("none", 1, "POST", "/core/smstest/", None), ("sms", 1, "POST", "/core/smstest/", None), ("none", 2, "POST", "/core/smstest/", None)]
    script = {"code": "#!/bin/sh\necho no", "args": [], "env_vars": [], "timeout": 5, "shell": "shell"}
    cases += [("none", 1, "POST", "/core/serverscript/test/", script), ("scripts", 1, "POST", "/core/serverscript/test/", script | {"code": "echo"}),
              ("none", 2, "POST", "/core/serverscript/test/", script)]

    count = 0
    try:
        for scenario, user, method, path, body in cases:
            setup(scenario)
            expected = django(method, path, body, user)
            expected_state = state()
            setup(scenario)
            actual = go_request(method, path, body, user_id=user)
            actual_state = state()
            label = (scenario, user, method, path, body)
            assert actual[0] == expected[0], (label, actual, expected)
            assert stamp(actual[1]) == stamp(expected[1]), (label, actual, expected)
            assert actual_state == expected_state, (label, actual_state, expected_state)
            count += 1

        # Go-only: documented deviations, each without side effects.
        go_only = [
            # Django reaches the NOT NULL column (500 + orphan audit row).
            ("manage", "POST", S, {"name": "n"}, 400, {"run_time": ["This field is required."]}),
            # Django renders the Site object itself for {{agent.*}} on a site; Go refuses unsupported lookups.
            ("manage", "PATCH", R, {"site": 31, "action": 34}, 400, "This URL action uses a template value that cannot be resolved."),
            # Django executes the script; the native API never does.
            ("scripts", "POST", "/core/serverscript/test/", script, 501, "Server-side script execution is not available in the native API."),
            # Django raises (500) on a missing object after sending; Go fails before sending.
            ("manage", "POST", T, base | {"run_instance_id": None}, 404, None),
            ("manage", "POST", T, base | {"run_instance_id": "missing"}, 404, None),
        ]
        for scenario, method, path, body, status, response in go_only:
            setup(scenario)
            before = state()
            actual = go_request(method, path, body, user_id=1)
            assert actual[0] == status and (response is None or actual[1] == response), (path, body, actual)
            assert state() == before, (path, body, "Go-only rejection had side effects")
            count += 1

        # Error text of a refused connection is library-specific; url/body/audit shape must match.
        refused_body = base | {"pattern": refused, "run_instance_type": "none"}
        setup("view")
        expected = django("POST", T, refused_body, 1)
        expected_state = state()
        setup("view")
        actual = go_request("POST", T, refused_body, user_id=1)
        actual_state = state()
        assert actual[0] == expected[0] == 200 and actual[1]["result"], (actual, expected)
        assert {k: actual[1][k] for k in ("url", "body")} == {k: expected[1][k] for k in ("url", "body")}, (actual, expected)
        assert actual_state == expected_state, (actual_state, expected_state)
        count += 1
    finally:
        server.shutdown()
        with connection.cursor() as cursor:
            cursor.execute("DROP TABLE IF EXISTS contract_schedule_ref")
        Agent.objects.all().delete()
    print(f"PASS {count} core schedule/URL-action/webterm/cache/SMS/server-script contracts")


if __name__ == "__main__":
    sys.path.insert(0, str(Path(__file__).resolve().parent))
    # Reuse the harness without editing it: its --email-only suite imports
    # compare_email.run, which is replaced by this module's run.
    sys.modules["compare_email"] = types.SimpleNamespace(run=run)
    sys.argv.append("--email-only")
    import compare_django
    compare_django.main()
