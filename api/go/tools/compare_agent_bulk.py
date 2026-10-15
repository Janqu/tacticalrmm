"""Bulk maintenance and bulk command/script/patch contracts.

Django's Celery tasks are executed synchronously with their NATS publication
captured; Go publishes to the isolated loopback broker. Never real agents.
"""
import copy
import hashlib
import json
import time
from contextlib import ExitStack
from datetime import datetime, timezone
from unittest.mock import AsyncMock, patch

from nats_fixture import responder


def run(seed, go_request, snapshot):
    from accounts.models import Role, User
    from agents.models import Agent, AgentHistory
    from clients.models import Client, Site
    from django.core.cache import cache
    from django.db import connection
    from rest_framework.test import APIClient
    from scripts.models import Script
    from scripts.tasks import bulk_command_task, bulk_script_task
    from winupdate.models import WinUpdate, WinUpdatePolicy
    from winupdate.tasks import bulk_check_for_updates_task, bulk_install_updates_task

    win, lin = "bulk-contract-agent-00031", "bulk-contract-agent-00032"
    fixed = datetime(2024, 1, 2, 3, 4, 5, 123400, tzinfo=timezone.utc)
    count = 0

    def setup(scope="all"):
        Agent.objects.all().delete();Script.objects.filter(pk=31).delete();seed()
        Client.objects.bulk_create([Client(id=31,name="A ü"),Client(id=32,name="B")])
        Site.objects.bulk_create([Site(id=31,name="A",client_id=31),Site(id=32,name="B",client_id=32)])
        Agent.objects.bulk_create([
            Agent(id=31,agent_id=win,hostname="Win ü",site_id=31,plat="windows",version="2.0.0",monitoring_type="server"),
            Agent(id=32,agent_id=lin,hostname="Lin",site_id=32,plat="linux",version="2.0.0",monitoring_type="workstation"),
        ])
        Agent.objects.update(created_time=fixed,modified_time=fixed)
        Script.objects.bulk_create([Script(id=31,name="Bulk script",shell="powershell",script_body="fixture ü",run_as_user=False)])
        Script.objects.filter(pk=31).update(created_time=fixed,modified_time=fixed)
        WinUpdate.objects.bulk_create([WinUpdate(id=31,agent_id=31,guid="g-1",kb="KB1",title="t",action="approve",installed=False)])
        with connection.cursor() as cursor:
            cursor.execute("SELECT setval(pg_get_serial_sequence('agents_agenthistory','id'),100,false)")
        denied = scope == "denied"
        Role.objects.filter(pk=1).update(can_run_bulk=not denied,can_edit_agent=not denied,can_list_agents=False)
        role=Role.objects.get(pk=1);role.can_view_clients.clear();role.can_view_sites.clear()
        if scope=="client":role.can_view_clients.add(31)
        if scope=="site":role.can_view_sites.add(32)
        User.objects.filter(pk=6).update(role_id=1)
        cache.clear()

    def state():
        # Django's task iterates an unordered queryset; history ids are
        # relabelled by agent so only membership/content is compared.
        histories = sorted(AgentHistory.objects.values(), key=lambda r: r["agent_id"])
        for row in histories:
            row["time"] = "<now>"
            row["id"] = f"<history of {row['agent_id']}>"
        agents = list(Agent.objects.order_by("id").values("id", "maintenance_mode"))
        policies = list(WinUpdatePolicy.objects.order_by("id").values("agent_id", "critical", "important"))
        updates = list(WinUpdate.objects.order_by("id").values("id", "agent_id", "action"))
        base = {k: v for k, v in snapshot().items() if k != "tokens"}
        # The task runs inside the reference request here; a real Celery worker
        # has no request user, so BaseAuditModel writes no policy audit.
        base["audit"] = [a for a in base["audit"] if a["object_type"] != "winupdatepolicy"]
        for entry in base["audit"]:  # values_list on an unordered queryset
            if entry["after_value"] and "agent_hostnames" in entry["after_value"]:
                entry["after_value"]["agent_hostnames"].sort()
        return {"base": base, "history": histories,
                "agents": agents, "policies": policies, "updates": updates}

    def django_call(method, path, data, user):
        published = []

        async def bulk_capture(*, items):
            published.extend(copy.deepcopy(items))

        async def nats_capture(self, data, timeout=30, wait=True):
            published.append((self.agent_id, copy.deepcopy(data)))

        client = APIClient()
        client.credentials(HTTP_AUTHORIZATION="Token " + hashlib.sha256(f"contract-user-{user}".encode()).hexdigest())
        with ExitStack() as stack:
            for task in (bulk_command_task, bulk_script_task, bulk_check_for_updates_task, bulk_install_updates_task):
                stack.enter_context(patch.object(task, "delay", side_effect=lambda *a, task=task, **k: task(*a, **k)))
            stack.enter_context(patch("scripts.tasks.abulk_nats_command", new=AsyncMock(side_effect=bulk_capture)))
            stack.enter_context(patch.object(Agent, "nats_cmd", new=nats_capture))
            stack.enter_context(patch("winupdate.tasks.time.sleep"))
            response = client.generic(method, path, json.dumps(data), content_type="application/json")
        result = response.status_code, json.loads(response.content) if response.content else None
        return result, published

    def go_call(method, path, data, user, expect):
        with ExitStack() as stack:
            peers = {s: stack.enter_context(responder(s, [None])) for s in (win, lin)}
            result = go_request(method, path, data, user_id=user)
            deadline = time.monotonic() + 5
            while sum(len(p.messages) for p in peers.values()) < expect and time.monotonic() < deadline:
                time.sleep(0.02)
            time.sleep(0.1)  # catch unexpected extra publications
        return result, [(s, m) for s, p in peers.items() for m in p.messages]

    def relabel(items):
        owners = dict(AgentHistory.objects.values_list("id", "agent_id"))
        out = copy.deepcopy(items)
        for _, payload in out:
            if "id" in payload:
                payload["id"] = f"<history of {owners.get(payload['id'])}>"
        return out

    def compare(method, path, data, *, user=1, scope="all", go_only_skip=None):
        nonlocal count
        setup(scope)
        expected, sent = django_call(method, path, data, user)
        if go_only_skip:
            sent = [item for item in sent if not go_only_skip(item)]
        sent = relabel(sent)
        expected_state = state()
        setup(scope)
        actual, published = go_call(method, path, data, user, len(sent))
        published = relabel(published)
        key = lambda item: (item[0], json.dumps(item[1], sort_keys=True, default=str))
        assert actual == expected, (path, data, user, scope, expected, actual)
        assert sorted(published, key=key) == sorted(sent, key=key), ("publication mismatch", data, sent, published)
        actual_state = state()
        if go_only_skip is None:
            assert actual_state == expected_state, ("state mismatch", data, expected_state, actual_state)
        count += 1

    maintenance = "/agents/maintenance/bulk/"
    bulk = "/agents/actions/bulk/"
    command = {"mode": "command", "monType": "all", "osType": "all", "cmd": "whoami ü", "shell": "cmd", "timeout": 30, "run_as_user": False}
    script = {"mode": "script", "monType": "all", "osType": "all", "script": 31, "args": ["-a", "ü"], "env_vars": ["A=B"], "timeout": 45, "run_as_user": True}
    try:
        users = ((1, "all"), (2, "all"), (2, "client"), (2, "site"), (2, "denied"), (3, "all"), (5, "all"), (6, "all"))
        for user, scope in users:
            for body in ({"type": "Client", "id": 31, "action": True}, {"type": "Site", "id": 32, "action": True},
                         {"type": "Client", "id": 32, "action": False}, {"type": "Site", "id": 999, "action": True}):
                compare("POST", maintenance, body, user=user, scope=scope)
        for body in ({"type": "Client", "id": 31, "action": "0"}, {"type": "Client", "id": 31, "action": 1},
                     {"type": "Agent", "id": 31, "action": True}, {"type": "Site", "id": 31, "action": "f"}):
            compare("POST", maintenance, body)
        compare("GET", maintenance, {}, user=2)

        targets = ({"target": "all"}, {"target": "client", "client": 31}, {"target": "site", "site": 32},
                   {"target": "agents", "agents": [win, lin]}, {"target": "agents", "agents": [lin]})
        for user, scope in users:
            for target in targets:
                compare("POST", bulk, {**command, **target}, user=user, scope=scope)
        for target in targets:
            compare("POST", bulk, {**script, **target})
        for changes in ({"osType": "windows"}, {"osType": "linux"}, {"osType": "darwin"}, {"monType": "servers"},
                        {"monType": "workstations"}, {"shell": "custom", "custom_shell": "/bin/zsh"},
                        {"shell": "custom", "custom_shell": None}, {"run_as_user": True}):
            compare("POST", bulk, {**command, "target": "all", **changes})
        compare("POST", bulk, {**script, "target": "all", "args": [], "env_vars": [], "custom_field": None,
                               "collector_all_output": False, "save_to_agent_note": False})
        # Combined collector + note: each history gets its completion marker.
        from core.models import CustomField
        CustomField.objects.filter(pk=331).delete()
        CustomField.objects.bulk_create([CustomField(id=331, model="agent", type="text", name="Bulk collector")])
        try:
            compare("POST", bulk, {**script, "target": "all", "custom_field": 331,
                                   "collector_all_output": True, "save_to_agent_note": True})
            with connection.cursor() as cursor:
                cursor.execute("SELECT count(*) FROM go_script_note_completion m JOIN agents_agenthistory h ON h.id=m.history_id WHERE h.custom_field_id=331 AND m.payload_identity IS NULL")
                assert cursor.fetchone()[0] == 2, "combined bulk histories need pending note markers"
        finally:
            CustomField.objects.filter(pk=331).delete()
        compare("POST", bulk, {**command, "target": "agents", "agents": []})
        compare("POST", bulk, {**command, "target": "bogus"})
        compare("POST", bulk, {**command, "target": "all", "mode": "unknown"})
        for patch_mode in ("scan", "install", "other"):
            compare("POST", bulk, {"mode": "patch", "patchMode": patch_mode, "target": "all", "monType": "all", "osType": "windows"})
        # Deliberate deviation: Django also sends Windows-update commands to POSIX agents.
        compare("POST", bulk, {"mode": "patch", "patchMode": "scan", "target": "all", "monType": "all", "osType": "all"},
                go_only_skip=lambda item: item[0] == lin)
        print(f"Agent bulk contracts: {count} comparisons passed")
        return count
    finally:
        Agent.objects.all().delete();seed()
