"""Local-only SNMP provisioning contracts; no scheduler worker or agent I/O."""
from concurrent.futures import ThreadPoolExecutor
from datetime import timedelta
from unittest.mock import AsyncMock, patch
import copy
import hashlib
import json


def run(seed, go_request, redis_url):
    from accounts.models import APIKey, Role, User
    from agents.models import Agent
    from autotasks.models import AutomatedTask, TaskResult
    from clients.models import Client, Site
    from core.models import GlobalKVStore
    from django.core.cache import cache
    from django.db import connection
    from django.utils import timezone
    from qdt_snmp.models import SnmpDevice
    from qdt_snmp.provisioning import ensure_probe_for_site, PROBE_SCRIPT
    from rest_framework.test import APIClient
    from scripts.models import Script
    import redis

    redis_client = redis.Redis.from_url(redis_url)
    role_cache_key = ":1:role_snmp-probe-1"

    base = "/qdt_snmp"
    site_path = f"{base}/sites/1/probe/"
    device_path = f"{base}/devices/51/probe/"
    device_data = {"site": 1, "name": "New printer", "ip": "192.0.2.10"}
    script_digest = hashlib.sha256(PROBE_SCRIPT.read_bytes()).hexdigest()
    count = 0

    def cleanup():
        SnmpDevice.objects.all().delete()
        AutomatedTask.objects.all().delete()
        Agent.objects.all().delete()
        Script.objects.all().delete()
        GlobalKVStore.objects.all().delete()

    def setup(mode="fresh"):
        cleanup()
        seed()
        Client.objects.bulk_create([Client(id=51, name="Other")])
        Site.objects.bulk_create([Site(id=51, client_id=51, name="Other")])
        now = timezone.now()
        Agent.objects.bulk_create([
            Agent(id=51, site_id=1, agent_id="go-snmp-provision-first-001", hostname="First", plat="linux", monitoring_type="server", last_seen=now),
            Agent(id=52, site_id=1, agent_id="go-snmp-provision-second-002", hostname="Second", plat="linux", monitoring_type="workstation", last_seen=now),
            Agent(id=53, site_id=51, agent_id="go-snmp-provision-foreign-003", hostname="Foreign", plat="linux", last_seen=now),
        ])
        SnmpDevice.objects.bulk_create([SnmpDevice(id=51, site_id=1, name="Printer", ip="192.0.2.1")])
        Role.objects.filter(pk=1).update(can_list_sites=True, can_manage_sites=True, can_run_scripts=True)
        if mode in ("existing", "stale", "expired", "rehome", "windows-rehome", "elevated"):
            ensure_probe_for_site(site=Site.objects.get(pk=1), api_url="https://api.example.test")
        if mode == "stale":
            Script.objects.update(script_body="stale body", shell="powershell")
            AutomatedTask.objects.update(enabled=False, actions=[])
            GlobalKVStore.objects.all().delete()
        if mode == "expired":
            APIKey.objects.filter(name="snmp-probe-1").update(expiration=now-timedelta(days=1))
        if mode == "elevated":
            role = Role.objects.get(name="snmp-probe-1")
            Role.objects.filter(pk=role.pk).update(is_superuser=True, can_run_scripts=True)
            role.can_view_clients.add(51)
            role.can_view_sites.add(51)
            User.objects.filter(username="snmp-probe-1").update(is_superuser=True, is_active=False)
        if mode in ("rehome", "windows-rehome"):
            Agent.objects.filter(pk=51).update(last_seen=None, plat="windows" if mode == "windows-rehome" else "linux")
        if mode == "offline":
            Agent.objects.update(last_seen=None)
        if mode == "assigned":
            SnmpDevice.objects.filter(pk=51).update(probe_agent_id=52)
        if mode == "no-run":
            Role.objects.filter(pk=1).update(can_run_scripts=False)
        if mode == "no-manage":
            Role.objects.filter(pk=1).update(can_manage_sites=False)
        if mode == "foreign":
            role = Role.objects.get(pk=1)
            role.can_view_clients.set([51])
            role.can_view_sites.set([51])
        cache.clear()

    def projection():
        scripts = list(Script.objects.filter(name="QDT SNMP Poller").order_by("id"))
        script_names = {s.pk: s.name for s in scripts}
        tasks = []
        for task in AutomatedTask.objects.order_by("name", "agent_id"):
            actions = copy.deepcopy(task.actions)
            for action in actions:
                if "script" in action:
                    action["script"] = script_names.get(action["script"], "missing")
                args = action.get("script_args", [])
                if "--url" in args:
                    args[args.index("--url")+1] = "<configured-api-url>"
            tasks.append({field: getattr(task, field) for field in (
                "name", "agent_id", "enabled", "task_type", "daily_interval",
                "task_repetition_interval", "task_repetition_duration")}|{"actions": actions})
        credentials = []
        for key in APIKey.objects.filter(name__startswith="snmp-probe-").select_related("user__role").order_by("name"):
            user, role = key.user, key.user.role
            credentials.append({
                "name": key.name, "username": user.username, "active": user.is_active,
                "superuser": user.is_superuser, "blocked": user.block_dashboard_login,
                "usable_password": user.has_usable_password(),
                "permissions": {f.name: getattr(role, f.name) for f in Role._meta.fields if f.get_internal_type()=="BooleanField"},
                "sites": sorted(role.can_view_sites.values_list("id", flat=True)),
                "clients": sorted(role.can_view_clients.values_list("id", flat=True)),
                "store_matches": any(key.key in (value, "sha256:" + hashlib.sha256(value.encode()).hexdigest()) for value in GlobalKVStore.objects.filter(name="snmp_api_key_"+key.name.removeprefix("snmp-probe-")).values_list("value", flat=True)),
                "expired": bool(key.expiration and key.expiration <= timezone.now()),
            })
        return {"scripts": [(s.name, s.shell, s.default_timeout, hashlib.sha256(s.script_body.encode()).hexdigest()) for s in scripts], "tasks": tasks, "credentials": credentials}

    def response_body(response):
        return json.loads(response.content) if response.content else None

    def normalize_response(body, path):
        body = copy.deepcopy(body)
        if isinstance(body, dict) and "ip" in body and "id" in body:
            body["id"] = "<device-id>"
        return body

    def compare(label, path=site_path, payload=None, mode="fresh", user=2, method="POST"):
        nonlocal count
        payload = {} if payload is None else payload
        setup(mode)
        client = APIClient()
        client.force_authenticate(User.objects.get(pk=user))
        response = client.generic(method, path, json.dumps(payload), content_type="application/json")
        expected = (response.status_code, normalize_response(response_body(response), path))
        expected_state = projection()
        setup(mode)
        actual = go_request(method, path, payload, user_id=user)
        actual = (actual[0], normalize_response(actual[1], path))
        assert actual == expected, (label, "response", expected, actual)
        assert projection() == expected_state, (label, "provisioned state", expected_state, projection())
        count += 1

    # Both Python on_commit paths are mocked, including POSIX rehome cleanup.
    with patch("qdt_snmp.provisioning.create_win_task_schedule.delay"), patch.object(Agent, "nats_cmd", new_callable=AsyncMock, return_value="ok"):
        try:
            for mode in ("fresh", "existing", "stale", "expired", "elevated", "rehome", "offline", "no-run", "no-manage", "foreign"):
                compare("site-"+mode, mode=mode)
            for payload in ({"agent_id":52}, {"agent_id":53}, {"agent_id":999}, {"agent_id":None}, {"agent_id":"bad"}, {"agent_id":0}, {"agent_id":-1}, {"agent_id":True}, {"agent_id":"52.0"}):
                compare("agent-selection-"+str(payload), payload=payload)
            for mode in ("fresh", "assigned", "offline", "no-run", "foreign"):
                compare("device-probe-"+mode, path=device_path, mode=mode)
            for mode in ("fresh", "existing", "offline", "no-run"):
                compare("device-create-"+mode, path=f"{base}/devices/", payload=device_data, mode=mode)
                compare("device-update-"+mode, path=f"{base}/devices/51/", payload={"name":"Renamed"}, mode=mode, method="PUT")
            compare("assigned-create", path=f"{base}/devices/", payload=device_data|{"probe_agent":52})
            compare("assigned-without-run", path=f"{base}/devices/", payload=device_data|{"probe_agent":52}, mode="no-run")
            compare("missing-site", path=f"{base}/sites/999/probe/", user=1)
            compare("missing-device", path=f"{base}/devices/999/probe/", user=1)

            # Concurrent requests must preserve identities and one task per site.
            setup()
            with ThreadPoolExecutor(max_workers=8) as pool:
                results = list(pool.map(lambda _: go_request("POST", site_path, {}, user_id=2), range(8)))
            assert all(status == 200 for status, _ in results), results
            assert AutomatedTask.objects.count() == Script.objects.count() == 1
            assert APIKey.objects.filter(name="snmp-probe-1").count() == 1
            assert GlobalKVStore.objects.filter(name="snmp_api_key_1").count() == 1
            before_ids = (AutomatedTask.objects.get().pk, Script.objects.get().pk, APIKey.objects.get(name="snmp-probe-1").key)
            assert go_request("POST", site_path, {}, user_id=2)[0] == 200
            assert before_ids == (AutomatedTask.objects.get().pk, Script.objects.get().pk, APIKey.objects.get(name="snmp-probe-1").key)
            state = projection()
            assert state["scripts"][0][3] == script_digest
            key = APIKey.objects.get(name="snmp-probe-1")
            secret = GlobalKVStore.objects.get(name="snmp_api_key_1").value
            assert len(secret) == 32 and key.key == "sha256:" + hashlib.sha256(secret.encode()).hexdigest()
            assert not key.user.has_usable_password() and key.user.block_dashboard_login
            assert TaskResult.objects.filter(task_id=before_ids[0]).count() <= 1
            args = AutomatedTask.objects.get().actions[0]["script_args"]
            assert args[args.index("--url")+1] == "https://api.example.test", "must use configured API URL"
            count += 6

            # Per-site credentials are distinct and cannot read another site's devices.
            assert go_request("POST", f"{base}/sites/51/probe/", {}, user_id=1)[0] == 200
            other = APIKey.objects.get(name="snmp-probe-51")
            assert other.key != key.key and other.user_id != key.user_id
            assert go_request("GET", f"{base}/probe/go-snmp-provision-foreign-003/devices/", headers={"X-API-KEY":secret})[0] == 403
            count += 3
            setup()
            with ThreadPoolExecutor(max_workers=8) as pool:
                results = list(pool.map(lambda site: go_request("POST", f"{base}/sites/{site}/probe/", {}, user_id=1), [1,51]*4))
            assert all(status == 200 for status, _ in results), results
            assert Script.objects.count() == 1 and AutomatedTask.objects.count() == 2
            assert APIKey.objects.filter(name__startswith="snmp-probe-").count() == 2
            assert GlobalKVStore.objects.filter(name__startswith="snmp_api_key_").count() == 2
            count += 2

            # Unsafe old Windows name-only schedule deletion must leave state intact.
            setup("windows-rehome")
            before = projection()
            response = go_request("POST", site_path, {}, user_id=2)
            assert response[0] >= 400, response
            assert projection() == before, "unsafe Windows rehome mutated state"
            count += 1

            setup()
            Agent.objects.filter(pk=51).update(plat="windows")
            assert go_request("POST", site_path, {}, user_id=2)[0] == 200
            result = TaskResult.objects.get()
            assert result.sync_status == "initial"
            TaskResult.objects.filter(pk=result.pk).update(sync_status="synced")
            AutomatedTask.objects.update(actions=[])
            assert go_request("POST", site_path, {}, user_id=2)[0] == 200
            result.refresh_from_db()
            assert result.sync_status == "notsynced"
            count += 2
            for unsafe in ("syncing", "syncuncertain", "pendingdeletion"):
                TaskResult.objects.filter(pk=result.pk).update(sync_status=unsafe)
                Script.objects.update(script_body="must remain stale on rejected repair")
                before = projection()
                assert go_request("POST", site_path, {}, user_id=2)[0] >= 400
                assert projection() == before, (unsafe, "repair escaped transaction")
                result.refresh_from_db()
                assert result.sync_status == unsafe
                count += 1
            TaskResult.objects.filter(pk=result.pk).update(sync_status="synced")
            with connection.cursor() as cursor:
                cursor.execute("INSERT INTO qdt_windows_task_sync_claim(agent_id,task_id,claimed_at) VALUES(%s,%s,now())", [51,result.task_id])
            before = projection()
            assert go_request("POST", site_path, {}, user_id=2)[0] >= 400
            assert projection() == before, "reset sync status bypassed durable claim"
            count += 1
            for claim_state in ("claimed", "published", "uncertain"):
                setup("rehome")
                task = AutomatedTask.objects.get()
                with connection.cursor() as cursor:
                    cursor.execute("INSERT INTO qdt_scheduled_task_claim(agent_id,task_id,occurrence,claimed_at,state) VALUES(%s,%s,'contract-occurrence',now(),%s)", [51,task.pk,claim_state])
                before = projection()
                assert go_request("POST", site_path, {}, user_id=2)[0] >= 400
                assert projection() == before, (claim_state, "POSIX rehome bypassed durable claim")
                count += 1
            for conflict in ("usable-password", "dashboard-login", "shared-role", "wrong-key-owner", "duplicate-kv"):
                setup("existing")
                service = User.objects.get(username="snmp-probe-1")
                if conflict == "usable-password":
                    User.objects.filter(pk=service.pk).update(password="pbkdf2_sha256$fake-local-only")
                elif conflict == "dashboard-login":
                    User.objects.filter(pk=service.pk).update(block_dashboard_login=False)
                elif conflict == "shared-role":
                    User.objects.filter(pk=3).update(role_id=service.role_id)
                elif conflict == "wrong-key-owner":
                    APIKey.objects.filter(name="snmp-probe-1").update(user_id=1)
                else:
                    GlobalKVStore.objects.create(name="snmp_api_key_1", value="local-conflict")
                before = (list(User.objects.order_by("id").values()), list(Role.objects.order_by("id").values()), list(APIKey.objects.order_by("id").values()), list(GlobalKVStore.objects.order_by("id").values()), list(AutomatedTask.objects.order_by("id").values()))
                response = go_request("POST", site_path, {}, user_id=2)
                assert response[0] >= 400, (conflict,response)
                after = (list(User.objects.order_by("id").values()), list(Role.objects.order_by("id").values()), list(APIKey.objects.order_by("id").values()), list(GlobalKVStore.objects.order_by("id").values()), list(AutomatedTask.objects.order_by("id").values()))
                assert after == before, (conflict, "identity conflict changed state")
                count += 1
            setup("existing")
            redis_client.set(role_cache_key, "local-test-stale-role", ex=60)
            assert go_request("POST", site_path, {}, user_id=2)[0] == 200
            assert redis_client.get(role_cache_key) is None, "service role cache survived committed repair"
            count += 1
            print(f"SNMP provision: {count} differential and native safety contracts passed")
            return count
        finally:
            redis_client.delete(role_cache_key)
            cleanup()
            seed()
