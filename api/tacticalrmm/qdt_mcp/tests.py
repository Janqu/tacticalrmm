from unittest.mock import AsyncMock, patch

from asgiref.sync import async_to_sync
from django.test import SimpleTestCase

from qdt_mcp.server import (
    _api_key,
    discover_snmp_device,
    get_event_log,
    list_alerts,
    list_snmp_device_presets,
    mcp_asgi_app,
    run_command,
    run_script_code,
    save_script,
    scan_snmp_subnet,
)


async def _call_app(headers, key_valid=False):
    """Run the asgi app against an http scope, returning the messages it sent."""
    sent = []

    async def receive():
        return {"type": "http.request", "body": b"", "more_body": False}

    async def send(msg):
        sent.append(msg)

    scope = {"type": "http", "path": "/mcp", "method": "POST", "headers": headers}
    with patch("qdt_mcp.server._key_is_valid", AsyncMock(return_value=key_valid)):
        await mcp_asgi_app(scope, receive, send)
    return sent


def _fake_client(payload):
    """An httpx.AsyncClient stand-in that always answers with payload."""
    response = AsyncMock()
    response.status_code = 200
    response.content = b"[]"
    response.json = lambda: payload

    client = AsyncMock()
    client.request.return_value = response
    client.__aenter__.return_value = client
    return client


async def _with_key(coro_fn, client, key="TESTKEY"):
    token = _api_key.set(key)
    try:
        with patch("qdt_mcp.server.httpx.AsyncClient", return_value=client):
            return await coro_fn()
    finally:
        _api_key.reset(token)


async def _run_command_with_key(key, client):
    await _with_key(
        lambda: run_command(agent_id="abc", command="whoami", shell="powershell"),
        client,
        key,
    )


class TestMCPAuth(SimpleTestCase):
    def test_missing_api_key_is_rejected(self):
        """An anonymous client must not reach the mcp app and enumerate the tools."""
        for headers in ([], [(b"x-api-key", b"")]):
            with self.subTest(headers=headers):
                sent = async_to_sync(_call_app)(headers)
                self.assertEqual(sent[0]["status"], 401)

    def test_unknown_api_key_is_rejected_before_the_handshake(self):
        """Presence of the header is not enough: an unknown key must not list tools."""
        sent = async_to_sync(_call_app)(
            [(b"x-api-key", b"NOT-A-REAL-KEY")], key_valid=False
        )
        self.assertEqual(sent[0]["status"], 401)

    def test_valid_api_key_reaches_the_mcp_app(self):
        """A key the backend accepts must be let through, with the key bound for tools."""
        reached = {}

        async def fake_app(scope, receive, send):
            reached["key"] = _api_key.get()

        with patch("qdt_mcp.server._app", fake_app):
            async_to_sync(_call_app)([(b"x-api-key", b"GOOD-KEY")], key_valid=True)

        self.assertEqual(reached["key"], "GOOD-KEY")

    def test_api_key_is_forwarded_verbatim(self):
        """Tools must pass the caller's key through so trmm applies their permissions."""
        client = _fake_client({})
        async_to_sync(_run_command_with_key)("SECRETKEY123", client)

        kwargs = client.request.call_args.kwargs
        self.assertEqual(kwargs["headers"]["X-API-KEY"], "SECRETKEY123")
        self.assertEqual(
            kwargs["json"],
            {
                "cmd": "whoami",
                "shell": "powershell",
                "timeout": 30,
                "run_as_user": False,
            },
        )


class TestDiscoverTemplateGuard(SimpleTestCase):
    """The discover args go through TestScript's server-side {{...}} expansion, so
    a community of {{global.snmp_api_key}} would send the probe key to a chosen
    host. Template syntax is therefore rejected before anything runs."""

    def test_template_syntax_is_rejected(self):
        base = {"agent_id": "abc", "ip": "10.0.0.1"}
        for override in (
            {"ip": "{{global.snmp_api_key}}"},
            {"community": "{{agent.hostname}}"},
        ):
            with self.subTest(**override):
                with self.assertRaises(RuntimeError):
                    async_to_sync(discover_snmp_device)(**{**base, **override})


class TestScanSubnetTemplateGuard(SimpleTestCase):
    """Same {{...}} expansion risk as discover_snmp_device, one host at a time
    becomes up to a thousand hosts for a subnet scan."""

    def test_template_syntax_is_rejected(self):
        base = {"agent_id": "abc", "cidr": "10.0.0.0/24"}
        for override in (
            {"cidr": "{{global.snmp_api_key}}"},
            {"community": "{{agent.hostname}}"},
        ):
            with self.subTest(**override):
                with self.assertRaises(RuntimeError):
                    async_to_sync(scan_snmp_subnet)(**{**base, **override})


class TestSnmpDevicePresets(SimpleTestCase):
    def _params(self, **kwargs):
        client = _fake_client([])
        async_to_sync(_with_key)(lambda: list_snmp_device_presets(**kwargs), client)
        return client.request.call_args.kwargs["params"]

    def test_no_filter_sends_no_params(self):
        self.assertEqual(self._params(), {})

    def test_device_type_is_passed_through(self):
        self.assertEqual(self._params(device_type="nas"), {"device_type": "nas"})


class TestAlertQuery(SimpleTestCase):
    """/alerts/ only applies its resolved and snoozed filters when the value is false,
    so sending true would silently return everything instead of narrowing."""

    def _body(self, **kwargs):
        client = _fake_client([])
        async_to_sync(_with_key)(lambda: list_alerts(**kwargs), client)
        return client.request.call_args.kwargs["json"]

    def test_defaults_to_open_alerts_only(self):
        self.assertEqual(
            self._body(days=7),
            {"timeFilter": 7, "resolvedFilter": False, "snoozedFilter": False},
        )

    def test_include_resolved_omits_the_filters(self):
        self.assertEqual(self._body(include_resolved=True), {"timeFilter": 30})

    def test_severity_and_client_are_passed_as_lists(self):
        body = self._body(severity=["error"], client_id=3)
        self.assertEqual(body["severityFilter"], ["error"])
        self.assertEqual(body["clientFilter"], [3])


class TestEventLogOrdering(SimpleTestCase):
    """Truncating to `limit` must keep the newest entries, whichever branch runs."""

    def _messages(self, log, **kwargs):
        client = _fake_client(log)
        result = async_to_sync(_with_key)(
            lambda: get_event_log(agent_id="abc", limit=2, **kwargs), client
        )
        return [e["message"] for e in result]

    def test_sorts_descending_when_entries_carry_a_timestamp(self):
        log = [
            {"time": "2026-07-25T01:00:00Z", "message": "older"},
            {"time": "2026-07-25T09:00:00Z", "message": "newer"},
            {"time": "2026-07-24T09:00:00Z", "message": "oldest"},
        ]
        self.assertEqual(self._messages(log), ["newer", "older"])

    def test_takes_the_tail_when_there_is_no_timestamp(self):
        log = [
            {"eventType": "error", "message": "oldest"},
            {"eventType": "error", "message": "middle"},
            {"eventType": "error", "message": "newest"},
        ]
        self.assertEqual(self._messages(log), ["newest", "middle"])

    def test_filters_by_event_type_before_truncating(self):
        log = [
            {"eventType": "information", "message": "noise"},
            {"eventType": "error", "message": "real"},
        ]
        self.assertEqual(self._messages(log, event_type="error"), ["real"])


class TestSaveScript(SimpleTestCase):
    """A partial update must not carry the tool's own defaults into the script:
    trmm merges whatever is sent, so an unset field has to stay out of the body."""

    def _call(self, **kwargs):
        client = _fake_client([{"id": 7, "name": "Vorlagen"}])
        async_to_sync(_with_key)(lambda: save_script(**kwargs), client)
        return client.request.call_args_list

    def test_create_posts_only_the_given_fields(self):
        calls = self._call(name="Vorlagen", script_body="whoami", shell="powershell")
        method, path = calls[0].args
        self.assertEqual((method, path), ("POST", "/scripts/"))
        self.assertEqual(
            calls[0].kwargs["json"],
            {"name": "Vorlagen", "script_body": "whoami", "shell": "powershell"},
        )

    def test_update_puts_to_the_script_and_omits_unset_fields(self):
        calls = self._call(script_id=7, script_body="whoami /all")
        self.assertEqual(calls[0].args, ("PUT", "/scripts/7/"))
        self.assertEqual(calls[0].kwargs["json"], {"script_body": "whoami /all"})


class TestDestructiveCommandGuard(SimpleTestCase):
    """A confirmed tool call is still just the model's or a confused user's
    judgement - whole-disk wipes, root-level mass deletion and the standard
    ransomware precursors (kill shadow copies/backups before encrypting) must
    be refused unconditionally, not just discouraged in the system prompt."""

    DESTRUCTIVE = [
        "format C: /y /q",
        "diskpart",
        "dd if=/dev/zero of=/dev/sda bs=1M",
        "rm -rf /",
        "rm -rf ~",
        "Remove-Item -Recurse -Force C:\\",
        "del /f /s /q C:\\*",
        "vssadmin delete shadows /all /quiet",
        "wbadmin delete catalog -quiet",
        "bcdedit /set {default} recoveryenabled no",
    ]

    def test_run_command_rejects_destructive_commands(self):
        for command in self.DESTRUCTIVE:
            with self.subTest(command=command):
                with self.assertRaises(RuntimeError):
                    async_to_sync(run_command)(
                        agent_id="abc", command=command, shell="bash"
                    )

    def test_run_script_code_rejects_destructive_code(self):
        for code in self.DESTRUCTIVE:
            with self.subTest(code=code):
                with self.assertRaises(RuntimeError):
                    async_to_sync(run_script_code)(agent_id="abc", code=code)

    def test_save_script_rejects_a_destructive_body(self):
        with self.assertRaises(RuntimeError):
            async_to_sync(save_script)(
                name="cleanup", script_body="rm -rf /", shell="shell"
            )

    def test_ordinary_commands_are_unaffected(self):
        client = _fake_client({"ok": True})
        async_to_sync(_with_key)(
            lambda: run_command(agent_id="abc", command="whoami", shell="bash"),
            client,
        )
        client.request.assert_called_once()

    def test_save_script_without_a_body_is_unaffected(self):
        calls = self._call(script_id=7, favorite=True)
        self.assertEqual(calls[0].kwargs["json"], {"favorite": True})

    def _call(self, **kwargs):
        client = _fake_client([{"id": 7, "name": "x"}])
        async_to_sync(_with_key)(lambda: save_script(**kwargs), client)
        return client.request.call_args_list

    def test_create_without_a_body_is_rejected(self):
        with self.assertRaises(RuntimeError):
            async_to_sync(_with_key)(
                lambda: save_script(name="Vorlagen"), _fake_client([])
            )


class TestManagerTools(SimpleTestCase):
    def test_routes_and_partial_payloads(self):
        from qdt_mcp import server

        cases = [
            (server.list_automation_policies, {}, "GET", "/automation/policies/", None),
            (server.get_automation_overview, {}, "GET", "/automation/policies/overview/", None),
            (server.save_automation_policy, {"data": {"name": "Test"}}, "POST", "/automation/policies/", {"name": "Test"}),
            (server.save_automation_policy, {"policy_id": 7, "data": {"active": False, "alert_template": None}}, "PUT", "/automation/policies/7/", {"active": False, "alert_template": None}),
            (server.delete_automation_policy, {"policy_id": 7}, "DELETE", "/automation/policies/7/", None),
            (server.get_automation_item, {"kind": "check", "item_id": 8, "status": True}, "GET", "/automation/checks/8/status/", None),
            (server.get_automation_item, {"kind": "task", "item_id": 8}, "GET", "/tasks/8/", None),
            (server.save_automation_item, {"kind": "task", "item_id": 8, "data": {"enabled": False}}, "PUT", "/tasks/8/", {"enabled": False}),
            (server.save_automation_item, {"kind": "check", "data": {"policy": 7, "check_type": "ping"}}, "POST", "/checks/", {"policy": 7, "check_type": "ping"}),
            (server.delete_automation_item, {"kind": "check", "item_id": 8}, "DELETE", "/checks/8/", None),
            (server.run_automation_task, {"task_id": 8, "agent_id": "abc"}, "POST", "/tasks/8/run/", {"agent_id": "abc"}),
            (server.list_alert_templates, {}, "GET", "/alerts/templates/", None),
            (server.save_alert_template, {"data": {"name": "Test"}}, "POST", "/alerts/templates/", {"name": "Test"}),
            (server.save_alert_template, {"template_id": 9, "data": {"matrix_channels": []}}, "PUT", "/alerts/templates/9/", {"matrix_channels": []}),
            (server.delete_alert_template, {"template_id": 9}, "DELETE", "/alerts/templates/9/", None),
            (server.get_alert, {"alert_id": 10}, "GET", "/alerts/10/", None),
            (server.update_alert, {"alert_id": 10, "action": "snooze", "snooze_days": 2}, "PUT", "/alerts/10/", {"type": "snooze", "snooze_days": 2}),
        ]
        for fn, kwargs, method, path, payload in cases:
            with self.subTest(tool=fn.__name__, kwargs=kwargs):
                client = _fake_client({"ok": True})
                async_to_sync(_with_key)(lambda: fn(**kwargs), client)
                call = client.request.call_args
                self.assertEqual(call.args, (method, path))
                self.assertEqual(call.kwargs.get("json"), payload)
                self.assertEqual(call.kwargs["headers"]["X-API-KEY"], "TESTKEY")

    def test_details_include_assignments(self):
        from qdt_mcp import server
        for fn, kwargs, paths in [
            (server.get_automation_policy, {"policy_id": 7}, ["/automation/policies/7/" + suffix for suffix in ("", "checks/", "tasks/", "related/")]),
            (server.get_alert_template, {"template_id": 9}, ["/alerts/templates/9/", "/alerts/templates/9/related/"]),
        ]:
            with self.subTest(tool=fn.__name__):
                client = _fake_client({})
                async_to_sync(_with_key)(lambda: fn(**kwargs), client)
                self.assertEqual([c.args for c in client.request.call_args_list], [("GET", path) for path in paths])

    def test_invalid_input_does_not_reach_api(self):
        from qdt_mcp import server
        cases = [
            (server.save_automation_policy, {"data": {}}),
            (server.save_alert_template, {"data": {}}),
            (server.save_automation_item, {"kind": "task", "data": {}}),
            (server.update_alert, {"alert_id": 1, "action": "snooze", "snooze_days": 0}),
            (server.save_automation_item, {"kind": "task", "item_id": 8, "data": {"actions": [{"command": "rm -rf /"}]}}),
        ]
        for fn, kwargs in cases:
            with self.subTest(tool=fn.__name__):
                with patch("qdt_mcp.server._api", new_callable=AsyncMock) as api:
                    with self.assertRaises((ValueError, RuntimeError)):
                        async_to_sync(fn)(**kwargs)
                    api.assert_not_called()
