"""Agent edit/uninstall, agent-scoped note/mesh aliases and CodeSign writes.

Django's NATS calls are captured and MeshCentral removal is patched to fail the
way an unconfigured Go MeshCentral does; Go publishes to the isolated loopback
broker. The code-signing service is a local stub. Never real agents or Mesh.
"""
import copy
import hashlib
import json
import re
import threading
import time
from contextlib import ExitStack
from datetime import datetime, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from unittest.mock import AsyncMock, patch

from nats_fixture import responder

WIN, LIN, HID = "agent-writes-contract-win01", "agent-writes-contract-lin01", "agent-writes-contract-hid01"
UUID = "00000000-0000-0000-0000-0000000000"
_service = {"requests": [], "url": None}
HTML = "<html page>"


class _TokenService(BaseHTTPRequestHandler):
    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        _service["requests"].append((self.path, self.headers.get("Content-Type"), body))
        status, reply = {"01": (200, b""), "02": (401, b'{"ret": "Token expired \\u00fc"}'),
                         "03": (500, b'{"ret": {"detail": "down"}}'), "04": (503, b"maintenance")}.get(
            body["token"][-2:], (400, b"not json"))
        self.send_response(status)
        self.end_headers()
        self.wfile.write(reply)

    def log_message(self, *args):
        pass


def diff(expected, actual, prefix=""):
    """Only the differing leaves, for readable assertion messages."""
    if isinstance(expected, dict) and isinstance(actual, dict):
        return [d for k in sorted(set(expected) | set(actual), key=str)
                for d in diff(expected.get(k, "<missing>"), actual.get(k, "<missing>"), f"{prefix}.{k}")]
    if isinstance(expected, list) and isinstance(actual, list) and len(expected) == len(actual):
        return [d for i, (e, a) in enumerate(zip(expected, actual)) for d in diff(e, a, f"{prefix}[{i}]")]
    return [] if expected == actual else [(prefix, expected, actual)]


def token_service():
    """Start the stub CHECK_TOKEN_URL service; returns AGENT_BASE_URL."""
    server = ThreadingHTTPServer(("127.0.0.1", 0), _TokenService)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    _service["url"] = f"http://127.0.0.1:{server.server_address[1]}"
    return _service["url"]


def run(seed, go_request, snapshot):
    from accounts.models import Role, User
    from agents.models import Agent, AgentCustomField, AgentHistory, Note
    from alerts.models import Alert, AlertTemplate, MatrixChannel
    from automation.models import Policy
    from checks.models import Check, CheckResult
    from clients.models import Client, Site
    from core.models import CodeSignToken, CoreSettings, CustomField
    from django.conf import settings
    from django.db import connection
    from django.test import override_settings
    from knox.models import AuthToken
    from logs.models import DebugLog, PendingAction
    from rest_framework.test import APIClient
    from software.models import InstalledSoftware
    from winupdate.models import WinUpdate, WinUpdatePolicy

    fixed = datetime(2024, 1, 2, 3, 4, 5, 123400, tzinfo=timezone.utc)
    future = datetime(2099, 1, 1, tzinfo=timezone.utc)
    count = 0

    def setup(scope="site", perms=True, dependents=False, token=None):
        Agent.objects.all().delete()
        for model in (Policy, AlertTemplate, CustomField, MatrixChannel, CodeSignToken, DebugLog):
            model.objects.all().delete()
        seed()
        CoreSettings.objects.update(mesh_token="ab" * 80, mesh_site="", agent_debug_level="info")
        Client.objects.bulk_create([Client(id=31, name="Acme ü"), Client(id=32, name="Other")])
        AlertTemplate.objects.bulk_create([AlertTemplate(id=41, name="Policy tpl", is_active=True), AlertTemplate(id=42, name="Site tpl", is_active=True)])
        Site.objects.bulk_create([Site(id=31, name="Main", client_id=31), Site(id=32, name="Hidden", client_id=32, alert_template_id=42)])
        Policy.objects.bulk_create([Policy(id=5, name="Servers", active=True, alert_template_id=41)])
        CustomField.objects.bulk_create([CustomField(id=3, model="agent", type="text", name="Owner")])
        MatrixChannel.objects.bulk_create([MatrixChannel(id=8, name="Ops", homeserver="https://m.example", room_id="!r", token_key="t", enabled=True)])
        Agent.objects.bulk_create([
            Agent(id=31, agent_id=WIN, hostname="Win ü", site_id=31, plat="windows", version="2.0.0", monitoring_type="server", mesh_node_id="1f" * 48, goarch="amd64", last_seen=fixed, boot_time=1700000000.5),
            Agent(id=32, agent_id=LIN, hostname="Lin", site_id=31, plat="linux", version="2.0.0", monitoring_type="workstation", mesh_node_id="20" * 48, default_shell="CMD"),
            Agent(id=33, agent_id=HID, hostname="Hidden", site_id=32, plat="windows", version="2.0.0", monitoring_type="server", mesh_node_id="21" * 48),
        ])
        Agent.objects.update(created_time=fixed, modified_time=fixed)
        with connection.cursor() as cursor:
            cursor.execute("SELECT setval(pg_get_serial_sequence('winupdate_winupdatepolicy','id'),100,false)")
        WinUpdatePolicy.objects.bulk_create([WinUpdatePolicy(agent_id=i) for i in (31, 32, 33)])
        WinUpdatePolicy.objects.update(created_time=fixed, modified_time=fixed)
        if dependents:
            Note.objects.create(agent_id=31, user_id=1, note="n")
            AgentHistory.objects.create(agent_id=31, type="cmd_run", username="x")
            Check.objects.bulk_create([Check(id=71, agent_id=31, check_type="ping", ip="127.0.0.1")])
            CheckResult.objects.create(agent_id=31, assigned_check_id=71)
            Alert.objects.bulk_create([Alert(id=81, agent_id=31, assigned_check_id=71, alert_type="check")])
            AgentCustomField.objects.create(agent_id=31, field_id=3, string_value="x")
            Agent.objects.get(pk=31).matrix_channels.add(8)
            PendingAction.objects.create(agent_id=31, action_type="schedreboot", details={})
            InstalledSoftware.objects.create(agent_id=31, software=[])
            WinUpdate.objects.create(agent_id=31, guid="g", kb="KB1", title="t")
            DebugLog.objects.create(agent_id=31, log_level="info", log_type="agent_issues", message="old")
            User.objects.bulk_create([User(id=40, username="agent-user-31", agent_id=31)])
            AuthToken.objects.bulk_create([AuthToken(digest="agent-user-token", token_key="agtokenk", user_id=40, expiry=future)])
        if token:
            CodeSignToken.objects.create(token=token)
        with connection.cursor() as cursor:
            cursor.execute("DELETE FROM go_mesh_sync")
            for table in ("agents_agentcustomfield", "agents_agent_matrix_channels", "logs_debuglog"):
                cursor.execute(f"SELECT setval(pg_get_serial_sequence('{table}','id'),1000,false)")
        Role.objects.filter(pk=1).update(can_edit_agent=perms, can_uninstall_agents=perms, can_manage_notes=perms,
                                         can_use_mesh=perms, can_code_sign=perms, can_list_agents=False)
        role = Role.objects.get(pk=1)
        role.can_view_clients.clear()
        role.can_view_sites.clear()
        if scope == "site":
            role.can_view_sites.add(31)
        _service["requests"].clear()

    def stamp(value):
        return value if value in (None, fixed) else "current timestamp"

    def state():
        # Login tokens are refreshed per request; only the agent user's token matters.
        base = {k: v for k, v in snapshot().items() if k != "tokens"}
        base["agent_user_tokens"] = AuthToken.objects.filter(user_id=40).count()
        agents = list(Agent.objects.order_by("id").values(
            "id", "description", "maintenance_mode", "policy_id", "site_id", "alert_template_id", "monitoring_type",
            "block_policy_inheritance", "time_zone", "default_shell", "default_shell_custom", "offline_time", "overdue_time",
            "check_interval", "overdue_email_alert", "overdue_text_alert", "overdue_dashboard_alert", "created_by",
            "modified_by", "modified_time", "hostname"))
        for row in agents:
            row["modified_time"] = stamp(row["modified_time"])
        policies = list(WinUpdatePolicy.objects.order_by("agent_id").values())
        for row in policies:
            row.pop("id")
            row["modified_time"] = stamp(row["modified_time"])
        with connection.cursor() as cursor:
            cursor.execute("SELECT count(*) FROM go_mesh_sync")
            mesh_sync = cursor.fetchone()[0]
        return {
            "base": base, "agents": agents, "policies": policies,
            "matrix": sorted(Agent.matrix_channels.through.objects.values_list("agent_id", "matrixchannel_id")),
            "custom": sorted(AgentCustomField.objects.values_list("agent_id", "field_id", "string_value", "bool_value", "multiple_value")),
            "debug": sorted(DebugLog.objects.values_list("agent_id", "log_level", "log_type", "message")),
            "dependents": [m.objects.count() for m in (Note, AgentHistory, Check, CheckResult, Alert, PendingAction, InstalledSoftware, WinUpdate)],
            "codesign": list(CodeSignToken.objects.values_list("token", flat=True)),
            "service": copy.deepcopy(_service["requests"]),
            "mesh_sync": mesh_sync,
        }

    def django_call(method, path, data, user):
        published, synced = [], []

        async def capture(self, data, timeout=30, wait=True):
            published.append((self.agent_id, copy.deepcopy(data)))
            return "ok"

        client = APIClient(raise_request_exception=False)
        client.credentials(HTTP_AUTHORIZATION="Token " + hashlib.sha256(f"contract-user-{user}".encode()).hexdigest())
        with ExitStack() as stack:
            stack.enter_context(patch.object(Agent, "nats_cmd", new=capture))
            stack.enter_context(patch("agents.views.sync_mesh_perms_task.delay", side_effect=lambda *a, **k: synced.append(1)))
            stack.enter_context(patch("agents.views.reload_nats"))
            stack.enter_context(patch("agents.tasks.send_agent_update_task.delay"))
            stack.enter_context(patch("agents.views.get_mesh_ws_url", return_value="ws://mesh.invalid"))
            stack.enter_context(patch("agents.views.remove_mesh_agent", new=AsyncMock(side_effect=Exception("MeshCentral is not configured"))))
            stack.enter_context(override_settings(CHECK_TOKEN_URL=_service["url"] + "/api/v2/checktoken"))
            body = "" if data is None else json.dumps(data)
            response = client.generic(method, path, body, content_type="application/json")
        try:
            content = None if response.status_code == 500 or not response.content else json.loads(response.content)
        except ValueError:
            content = HTML  # Django's URL-resolver 404 page; only the status is compared
        return (response.status_code, content), published, bool(synced)

    def go_call(method, path, data, user, subjects, expect, reply=None):
        with ExitStack() as stack:
            peers = {s: stack.enter_context(responder(s, [reply])) for s in subjects}
            status, content = go_request(method, path, data, user_id=user)
            deadline = time.monotonic() + 5
            while sum(len(p.messages) for p in peers.values()) < expect and time.monotonic() < deadline:
                time.sleep(0.02)
            time.sleep(0.1)  # catch unexpected extra publications
        return (status, None if status == 500 else content), [(s, m) for s, p in peers.items() for m in p.messages]

    def mesh_urls(result):
        status, body = result
        if isinstance(body, dict) and "control" in body:
            body = {k: re.sub(r"login=[^&]+", "login=<token>", v) if isinstance(v, str) else v for k, v in body.items()}
            body["status"] = "<not compared: Go reports no status>"
        return status, body

    def compare(method, path, data=None, *, user=1, scope="site", perms=True, dependents=False, token=None,
                compare_state=True, normalize=lambda r: r, reply=None):
        nonlocal count
        setup(scope, perms, dependents, token)
        expected, sent, synced = django_call(method, path, data, user)
        expected_state = state()
        setup(scope, perms, dependents, token)
        actual, published = go_call(method, path, data, user, (WIN, LIN, HID), len(sent), reply)
        actual_state = state()
        if expected[1] is HTML:
            actual = (actual[0], HTML)
        assert normalize(actual) == normalize(expected), (method, path, data, user, expected, actual)
        assert sorted(published, key=repr) == sorted(sent, key=repr), ("publication mismatch", path, sent, published)
        if compare_state:
            # Celery's sync_mesh_perms_task.delay() corresponds to the Go outbox row.
            assert actual_state.pop("mesh_sync") == int(synced) and expected_state.pop("mesh_sync") == 0, ("mesh sync", path, data)
            assert actual_state == expected_state, ("state mismatch", method, path, data, diff(expected_state, actual_state))
        count += 1

    agent = lambda agent_id: f"/agents/{agent_id}/"
    try:
        # Edit: permissions, lookup and validation.
        compare("PUT", "/agents/short/", {}, user=1)
        compare("PUT", agent("agent-writes-contract-unknown"), {}, user=1)
        for user in (2, 3, 6):
            compare("PUT", agent(WIN), {"description": "x"}, user=user)
        compare("PUT", agent(HID), {"description": "x"}, user=2)
        compare("PUT", agent(WIN), {"description": "x"}, user=2, perms=False)
        for body in (
            {"monitoring_type": "x", "offline_time": -1, "site": 999, "policy": "", "matrix_channels": "8", "maintenance_mode": None},
            {"site": None, "policy": "abc", "time_zone": "Mars/Base", "check_interval": "1.5", "default_shell": "zsh"},
            {"site": "", "matrix_channels": [None], "description": "d" * 256, "default_shell_custom": None, "overdue_time": 2147483648},
            {"default_shell": "bash"}, {"default_shell": "custom", "default_shell_custom": "  "},
        ):
            compare("PUT", agent(WIN), body, user=2)
        compare("PUT", agent(LIN), {"default_shell": "powershell"}, user=2)
        # Successful edits, including the frontend's full payload with read-only extras.
        for body in (
            {},
            {"description": " Neu ü ", "maintenance_mode": "true", "matrix_channels": [8, "8"], "time_zone": "Europe/Berlin", "hostname": "ignored"},
            {"matrix_channels": [8]}, {"time_zone": ""}, {"description": None, "time_zone": None},
            {"policy": 5}, {"monitoring_type": "workstation"}, {"block_policy_inheritance": True},
            {"overdue_email_alert": True, "overdue_text_alert": "f", "overdue_dashboard_alert": 1, "offline_time": "10", "overdue_time": 0, "check_interval": 30.0},
            {"default_shell": "custom", "default_shell_custom": " /bin/pwsh "},
            {"winupdatepolicy": [{"critical": "approve", "run_time_days": [1, "2"], "reprocess_failed_times": "3", "modified_by": "spoof", "created_by": "", "id": 999}]},
            {"winupdatepolicy": [{"agent": 31, "policy": None}]},
            {"custom_fields": [{"field": 3, "string_value": "Alice"}, {"field": 3, "bool_value": True, "multiple_value": ["a", None]}]},
            {"custom_fields": []},
            {"id": 31, "agent_id": WIN, "site": 31, "policy": None, "monitoring_type": "server", "description": "Frontend",
             "matrix_channels": [], "time_zone": None, "default_shell": "use_global", "default_shell_custom": "", "status": "online",
             "winupdatepolicy": [{"id": 1, "agent": 31, "policy": None, "critical": "manual", "important": "inherit", "moderate": "inherit",
                                  "low": "inherit", "other": "inherit", "run_time_hour": 3, "run_time_frequency": "inherit", "run_time_days": [],
                                  "run_time_day": 1, "reboot_after_install": "inherit", "reprocess_failed_inherit": True,
                                  "reprocess_failed": False, "reprocess_failed_times": 5, "email_if_fail": False}],
             "custom_fields": [{"field": 3, "string_value": "Frontend"}]},
        ):
            compare("PUT", agent(WIN), body, user=2)
        compare("PUT", agent(LIN), {"description": "normalised shell"}, user=2)  # stored "CMD" -> validate()
        compare("PUT", agent(WIN), {"site": 32}, user=1)  # site alert template re-evaluation
        compare("PUT", agent(WIN), {"site": 32, "policy": 5, "monitoring_type": "workstation"}, user=5)
        # Django commits the agent before later steps fail; Go validates first and stays atomic.
        for body in ({"description": "partial", "winupdatepolicy": [{"critical": "bad"}]},
                     {"winupdatepolicy": "x"}, {"winupdatepolicy": [None]}, {"winupdatepolicy": [5]},
                     {"description": "partial", "custom_fields": [{"field": 999}]}):
            compare("PUT", agent(WIN), body, user=2, compare_state=False)

        # Uninstall.
        compare("DELETE", agent("agent-writes-contract-unknown"), user=1)
        compare("DELETE", agent(HID), user=2)
        compare("DELETE", agent(WIN), user=2, perms=False)
        compare("DELETE", agent(WIN), user=3)
        compare("DELETE", agent(WIN), user=2, dependents=True)
        compare("DELETE", agent(LIN), user=2)
        compare("DELETE", agent(HID), user=1)

        # Agent-scoped aliases.
        compare("POST", agent(WIN) + "notes/", {"note": "x"}, user=2, perms=False)
        compare("POST", agent(WIN) + "notes/", {"note": "x"}, user=2)
        compare("POST", agent(WIN) + "meshcentral/", user=2, reply="ok")
        compare("POST", agent(HID) + "meshcentral/", user=2)
        compare("GET", agent(WIN) + "meshcentral/recover/", user=2, normalize=mesh_urls)
        compare("GET", agent(WIN) + "meshcentral/recover/", user=2, perms=False)

        # CodeSign PATCH/POST against the stub token service.
        compare("PATCH", "/core/codesign/", {"token": "x"}, user=2, perms=False)
        for body in ({"token": "not-a-uuid"}, {"token": ""}, {}, {"token": 5}, {"token": UUID + "02"},
                     {"token": UUID + "03"}, {"token": UUID + "04"}, {"token": UUID + "05"},
                     {"token": " {" + UUID.upper() + "01} "}, {"token": "urn:uuid:" + UUID + "01"}):
            compare("PATCH", "/core/codesign/", body, user=2)
        compare("PATCH", "/core/codesign/", {"token": UUID + "01"}, user=2, token=UUID + "02")
        compare("POST", "/core/codesign/", user=2)
        compare("POST", "/core/codesign/", user=2, token=UUID + "02")
        compare("POST", "/core/codesign/", user=2, token="")
        # A valid token: Django dispatches upstream code-signed agentupdate to every
        # agent; Go confirms the token and deliberately answers 501 (QDT artifacts).
        setup(token=UUID + "01")
        expected, sent, _ = django_call("POST", "/core/codesign/", None, 2)
        assert expected == (200, "Agents will be code signed shortly"), expected
        setup(token=UUID + "01")
        actual, published = go_call("POST", "/core/codesign/", None, 2, (WIN, LIN, HID), 0)
        assert actual[0] == 501 and not published and len(_service["requests"]) == 1, actual
        count += 1
    finally:
        Agent.objects.all().delete()
    print(f"Agent write contracts: {count} passed")
