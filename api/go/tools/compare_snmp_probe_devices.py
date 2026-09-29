"""Dedicated SNMP probe read credentials and device assignment contracts."""
from datetime import datetime, timedelta, timezone
import hashlib
import json


def run(seed, go_request):
    from accounts.models import APIKey, Role, User
    from agents.models import Agent
    from autotasks.models import AutomatedTask
    from clients.models import Client, Site
    from qdt_snmp.models import SnmpDevice
    from rest_framework.test import APIClient

    first = "go-snmp-probe-agent-first-001"
    second = "go-snmp-probe-agent-other-002"
    foreign = "go-snmp-probe-agent-foreign-003"
    key = "LOCAL-ONLY-SNMP-SITE-ONE-KEY"

    def setup():
        SnmpDevice.objects.all().delete()
        Agent.objects.all().delete()
        User.objects.filter(pk=51).delete()
        Role.objects.filter(pk=51).delete()
        seed()
        Client.objects.bulk_create([Client(id=51, name="Other")])
        Site.objects.bulk_create([Site(id=51, client_id=51, name="Other")])
        Agent.objects.bulk_create([
            Agent(id=51, site_id=1, agent_id=first, hostname="First"),
            Agent(id=52, site_id=1, agent_id=second, hostname="Second"),
            Agent(id=53, site_id=51, agent_id=foreign, hostname="Foreign"),
        ])
        AutomatedTask.objects.bulk_create([
            AutomatedTask(id=51, name="QDT SNMP Poller", agent_id=51),
            AutomatedTask(id=52, name="QDT SNMP Poller", agent_id=52),
        ])
        role = Role.objects.create(id=51, name="snmp-probe-1", can_list_sites=True)
        role.can_view_sites.add(1)
        user = User.objects.create(id=51, username="snmp-probe-1", role=role, is_active=True, block_dashboard_login=True)
        APIKey.objects.create(id=51, name="snmp-probe-1", key=key, user=user)
        SnmpDevice.objects.bulk_create([
            SnmpDevice(id=51, site_id=1, name="A default", ip="192.0.2.1", community="LOCAL-ONLY-default", metric_map={"supply.black": {"oid": "1.3.6.1.2.1.1", "scale": 0.5}}),
            SnmpDevice(id=52, site_id=1, name="B explicit", ip="192.0.2.2", port=1161, probe_agent_id=51, community="LOCAL-ONLY-explicit"),
            SnmpDevice(id=53, site_id=1, name="C other probe", ip="192.0.2.3", probe_agent_id=52, community="LOCAL-ONLY-other"),
            SnmpDevice(id=54, site_id=1, name="D disabled", ip="192.0.2.4", enabled=False, probe_agent_id=51, community="MUST-NOT-EXPOSE-disabled"),
            SnmpDevice(id=55, site_id=51, name="E foreign", ip="192.0.2.5", community="MUST-NOT-EXPOSE-foreign"),
            SnmpDevice(id=56, site_id=51, name="F bad assignment", ip="192.0.2.6", probe_agent_id=51, community="MUST-NOT-EXPOSE-foreign-assigned"),
        ])

    def snapshot():
        return (list(SnmpDevice.objects.order_by("id").values()),
                list(AutomatedTask.objects.order_by("id").values()),
                list(APIKey.objects.order_by("id").values()))

    def compare(label, change=lambda: None, agent=first, headers=None, method="GET", expected_ids=None):
        setup()
        change()
        path = f"/qdt_snmp/probe/{agent}/devices/"
        if headers is None:
            headers = {"X-API-KEY": key}
        client = APIClient(raise_request_exception=False)
        before = snapshot()
        response = client.generic(method, path, **{"HTTP_" + k.upper().replace("-", "_"): v for k, v in headers.items()})
        expected = (response.status_code, json.loads(response.content) if response.content and response.status_code < 500 else None)
        actual = go_request(method, path, headers=headers)
        assert actual == expected, (label, expected[0], actual[0], "response differs")
        assert snapshot() == before, (label, "read changed state")
        if actual[0] == 200 and method == "GET":
            if expected_ids is not None:
                assert [row["id"] for row in actual[1]] == expected_ids, (label, "wrong device scope")
            for row in actual[1]:
                assert set(row) == {"id", "name", "device_type", "ip", "port", "community", "metric_map"}
                assert not row["community"].startswith("MUST-NOT-EXPOSE")

    cases = [
        ("default-first", {}, [51, 52]),
        ("explicit-second", {"agent": second}, [53]),
        ("head", {"method": "HEAD"}, None),
        ("no-key", {"headers": {}}, None),
        ("bad-key", {"headers": {"X-API-KEY": "invalid-local-key"}}, None),
        ("knox-only", {"headers": {"Authorization": "Token " + hashlib.sha256(b"contract-user-1").hexdigest()}}, None),
        ("knox-does-not-override", {"headers": {"X-API-KEY": key, "Authorization": "Token invalid"}}, [51, 52]),
        ("unknown-agent", {"agent": "go-snmp-probe-unknown-agent-004"}, None),
        ("foreign-agent", {"agent": foreign}, None),
        ("inactive", {"change": lambda: User.objects.filter(pk=51).update(is_active=False)}, None),
        ("expired", {"change": lambda: APIKey.objects.filter(pk=51).update(expiration=datetime.now(timezone.utc)-timedelta(days=1))}, None),
        ("valid-expiration", {"change": lambda: APIKey.objects.filter(pk=51).update(expiration=datetime.now(timezone.utc)+timedelta(days=1))}, [51, 52]),
        ("wrong-key-name", {"change": lambda: APIKey.objects.filter(pk=51).update(name="admin-key")}, None),
        ("wrong-user-name", {"change": lambda: User.objects.filter(pk=51).update(username="other-admin")}, None),
        ("superuser-wrong-name", {"change": lambda: User.objects.filter(pk=51).update(username="different-admin", is_superuser=True)}, None),
        ("wrong-key-owner", {"change": lambda: APIKey.objects.filter(pk=51).update(user_id=1)}, None),
        ("missing-role", {"change": lambda: User.objects.filter(pk=51).update(role_id=None)}, None),
        ("permission-revoked", {"change": lambda: Role.objects.filter(pk=51).update(can_list_sites=False)}, None),
        ("site-revoked", {"change": lambda: Role.objects.get(pk=51).can_view_sites.set([51])}, None),
        ("installer", {"change": lambda: User.objects.filter(pk=51).update(is_installer_user=True)}, None),
        ("default-disabled-still-owner", {"change": lambda: AutomatedTask.objects.filter(pk=51).update(enabled=False)}, [51, 52]),
        ("default-moved", {"change": lambda: AutomatedTask.objects.filter(pk=51).update(agent_id=52)}, [52]),
        ("default-removed", {"change": lambda: AutomatedTask.objects.filter(pk=51).delete()}, [52]),
        ("no-default", {"change": lambda: AutomatedTask.objects.all().delete()}, [52]),
        ("explicit-reassigned", {"change": lambda: SnmpDevice.objects.filter(pk=52).update(probe_agent_id=52)}, [51]),
        ("explicit-disabled", {"change": lambda: SnmpDevice.objects.filter(pk=52).update(enabled=False)}, [51]),
        ("empty-device-set", {"change": lambda: SnmpDevice.objects.filter(site_id=1).update(enabled=False)}, []),
    ]
    try:
        for label, kwargs, expected_ids in cases:
            compare(label, **kwargs, expected_ids=expected_ids)
        print(f"SNMP probe device contracts: {len(cases)} comparisons passed")
        return len(cases)
    finally:
        SnmpDevice.objects.all().delete()
        Agent.objects.all().delete()
        User.objects.filter(pk=51).delete()
        Role.objects.filter(pk=51).delete()
        seed()
