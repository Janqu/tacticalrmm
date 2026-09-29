"""Probe ingest lifecycle and transaction contracts; no external delivery I/O."""
import json
from datetime import datetime, timezone
from concurrent.futures import ThreadPoolExecutor
from unittest.mock import patch


def run(seed, go_request):
    from accounts.models import APIKey, Role, User
    from agents.models import Agent
    from alerts.models import Alert
    from alerts.signals import push_new_alert
    from autotasks.models import AutomatedTask
    from clients.models import Client, Site
    from django.db import connection
    from django.db.models.signals import post_save
    from qdt_snmp.models import SnmpDevice, SnmpAlert, SnmpReading
    from rest_framework.test import APIClient

    agent = "go-snmp-ingest-probe-agent-001"
    path = f"/qdt_snmp/probe/{agent}/devices/"
    key = "LOCAL-ONLY-SNMP-INGEST-KEY"
    headers = {"X-API-KEY": key}
    old = datetime(2024, 1, 2, tzinfo=timezone.utc)

    def setup(change=lambda: None):
        SnmpDevice.objects.all().delete()
        Alert.objects.all().delete()
        Agent.objects.all().delete()
        User.objects.filter(pk=51).delete()
        Role.objects.filter(pk=51).delete()
        seed()
        Client.objects.bulk_create([Client(id=51, name="Other")])
        Site.objects.bulk_create([Site(id=51, client_id=51, name="Other")])
        Agent.objects.bulk_create([
            Agent(id=51, site_id=1, agent_id=agent, hostname="Probe", monitoring_type="server"),
            Agent(id=52, site_id=1, agent_id="go-snmp-ingest-other-agent-002", hostname="Other"),
        ])
        AutomatedTask.objects.bulk_create([AutomatedTask(id=51, name="QDT SNMP Poller", agent_id=51)])
        role = Role.objects.create(id=51, name="snmp-probe-1", can_list_sites=True)
        role.can_view_sites.add(1)
        user = User.objects.create(id=51, username="snmp-probe-1", role=role, is_active=True)
        APIKey.objects.create(id=51, name="snmp-probe-1", key=key, user=user)
        SnmpDevice.objects.bulk_create([
            SnmpDevice(id=51, site_id=1, name="Printer", ip="192.0.2.51", last_seen=old, model_name="Old", serial="Old serial"),
            SnmpDevice(id=52, site_id=1, name="Switch", device_type="switch", ip="192.0.2.52", probe_agent_id=51),
            SnmpDevice(id=53, site_id=1, name="UPS", device_type="ups", ip="192.0.2.53", probe_agent_id=51),
            SnmpDevice(id=54, site_id=1, name="Other probe", ip="192.0.2.54", probe_agent_id=52),
            SnmpDevice(id=55, site_id=1, name="Disabled", ip="192.0.2.55", enabled=False),
            SnmpDevice(id=56, site_id=51, name="Foreign", ip="192.0.2.56", probe_agent_id=51),
        ])
        SnmpDevice.objects.all().update(modified_time=old)
        change()

    def normalize_time(value):
        if value is None or value == old:
            return value
        assert abs((datetime.now(timezone.utc) - value).total_seconds()) < 30, value
        return "now"

    def state():
        devices = list(SnmpDevice.objects.order_by("id").values("id", "last_seen", "last_error", "model_name", "serial", "switch_snapshot", "modified_time"))
        for row in devices:
            row["last_seen"] = normalize_time(row["last_seen"])
            if "collected_at" in row["switch_snapshot"]:
                stamp = datetime.fromisoformat(row["switch_snapshot"]["collected_at"])
                row["switch_snapshot"]["collected_at"] = normalize_time(stamp)
        readings = list(SnmpReading.objects.order_by("id").values_list("device_id", "metric", "value", "text"))
        alerts = list(Alert.objects.order_by("id").values("agent_id", "alert_type", "severity", "message", "resolved", "hidden", "snoozed", "resolved_on"))
        for row in alerts:
            row["resolved_on"] = normalize_time(row["resolved_on"])
        links = list(SnmpAlert.objects.order_by("device_id", "metric").values_list("device_id", "metric", "severity", "alert__message"))
        return devices, readings, alerts, links

    def compare(label, polls, change=lambda: None, request_headers=None):
        request_headers = headers if request_headers is None else request_headers
        setup(change)
        client = APIClient(raise_request_exception=False)
        client.credentials(**{"HTTP_" + k.upper().replace("-", "_"): v for k, v in request_headers.items()})
        expected = []
        for body in polls:
            response = client.post(path, body, format="json")
            expected.append(((response.status_code, json.loads(response.content) if response.status_code < 500 else None), state()))
        setup(change)
        initial_alerts = Alert.objects.count()
        for body, (response, expected_state) in zip(polls, expected):
            actual = go_request("POST", path, body, headers=request_headers)
            assert actual == response, (label, body, response, actual)
            assert state() == expected_state, (label, body, expected_state, state())
        with connection.cursor() as cursor:
            cursor.execute("SELECT count(*) FROM qdt_snmp_alert_context")
            assert cursor.fetchone()[0] == Alert.objects.count() - initial_alerts, (label, "missing durable origin")

    def legacy_link(resolved=False, missing=False, snoozed=False):
        alert = None if missing else Alert.objects.create(agent_id=51,alert_type="custom",severity="warning",message="Legacy warning",resolved=resolved,snoozed=snoozed)
        SnmpAlert.objects.create(device_id=51,metric="supply.black",severity="warning",alert=alert)

    def poll(value, device=51, metric="supply.black"):
        return [{"id": device, "reachable": True, "metrics": {metric: value}}]

    snapshot = {"ports": [{"index": 1, "name": "eth1", "in_octets": "18446744073709551615", "oper_status": 1}], "poe_ports": [], "poe_power": [], "incomplete": False}
    cases = [
        ("empty", [[]]),
        ("lifecycle", [poll(30), poll(20), poll(20), poll(10), poll(None), [{"id":51,"reachable":False}], [{"id":51,"reachable":False,"error":"timeout"}], poll(15), poll(30)]),
        ("inclusive-above", [poll(80,53,"output.load_percent"),poll(95,53,"output.load_percent"),poll(79,53,"output.load_percent")]),
        ("null-and-unmapped", [[{"id":51,"reachable":True,"metrics":{"supply.black":None,"unknown":1}}]]),
        ("model-serial", [[{"id":51,"reachable":True,"model_name":" New ","serial":" SN "}],[{"id":51,"reachable":True,"model_name":"","serial":None}],[{"id":51,"reachable":False,"model_name":"Ignored","serial":"Ignored","metrics":{"supply.black":1}}]]),
        ("switch-snapshot", [[{"id":52,"reachable":True,"switch_snapshot":snapshot}],[{"id":52,"reachable":False,"switch_snapshot":{"incomplete":True}}]]),
        ("printer-ignores-snapshot", [[{"id":51,"reachable":True,"switch_snapshot":snapshot}]]),
        ("multi-device", [[{"id":53,"reachable":False},{"id":51,"reachable":True,"metrics":{"supply.cyan":15,"supply.black":5}}]]),
        ("duplicate", [[{"id":51,"reachable":True},{"id":51,"reachable":False}]]),
        ("foreign", [[{"id":51,"reachable":False},{"id":56,"reachable":False}]]),
        ("other-probe", [[{"id":54,"reachable":False}]]),
        ("disabled", [[{"id":55,"reachable":False}]]),
        ("unknown", [[{"id":999,"reachable":False}]]),
        ("invalid", [{}, [None], [{}], [{"id":True,"reachable":None}], [{"id":51,"reachable":True,"metrics":{"x":"NaN"}}]]),
        ("coercions", [[{"id":"51.0","reachable":"yes","model_name":42,"metrics":{"supply.black":"1.5"},"ignored":42}]]),
        ("float-format", [poll(1e-5), poll(1e-4), poll(1e15), poll(1e16)]),
    ]
    count = 0
    # Python's signal dereferences agent.client even for agentless alerts. Disable
    # it here to isolate persistence contracts and prevent Firebase I/O; native
    # queue tests cover notification creation and delivery separately.
    disconnected = post_save.disconnect(push_new_alert, sender=Alert)
    try:
        with patch("qdt_snmp.alerting._notify"), patch("alerts.matrix.queue_matrix_alert"):
            for label, polls in cases:
                compare(label, polls)
                count += len(polls)
            compare("custom-thresholds", [poll(15),poll(9),poll(21)], lambda: SnmpDevice.objects.filter(pk=51).update(thresholds={"supply.":{"warning":18,"error":12},"supply.black":{"warning":10,"error":5}}))
            count += 3
            compare("empty-override", [poll(1)], lambda: SnmpDevice.objects.filter(pk=51).update(thresholds={"supply.black":{}}))
            compare("manually-resolved-link", [poll(15),poll(5)], lambda: legacy_link(resolved=True))
            compare("deleted-alert-link", [poll(15),poll(50)], lambda: legacy_link(missing=True))
            compare("snoozed-recovery", [poll(50)], lambda: legacy_link(snoozed=True))
            count += 6
            for label, request_headers in [("no-key",{}),("bad-key",{"X-API-KEY":"invalid-local-key"})]:
                compare(label, [poll(1)], request_headers=request_headers)
                count += 1
        # Inject failure after earlier writes to prove the whole request rolls back.
        setup()
        before = state()
        with connection.cursor() as cursor:
            cursor.execute("ALTER TABLE qdt_snmp_snmpreading ADD CONSTRAINT go_snmp_ingest_failure CHECK (metric <> 'reject-reading') NOT VALID")
        try:
            result = go_request("POST",path,[{"id":51,"reachable":True,"metrics":{"supply.black":1}},{"id":53,"reachable":True,"metrics":{"reject-reading":1}}],headers=headers)
            assert result[0] == 500 and state() == before, ("rollback",result,state())
            with connection.cursor() as cursor:
                cursor.execute("SELECT count(*) FROM qdt_snmp_alert_context")
                assert cursor.fetchone()[0] == 0
            count += 1
        finally:
            with connection.cursor() as cursor:
                cursor.execute("ALTER TABLE qdt_snmp_snmpreading DROP CONSTRAINT go_snmp_ingest_failure")
        setup()
        with ThreadPoolExecutor(max_workers=4) as pool:
            results = list(pool.map(lambda _: go_request("POST",path,poll(1),headers=headers),range(4)))
        assert all(status==200 for status,_ in results), results
        assert sum(len(body["alerts"]) for _,body in results)==1, results
        assert SnmpAlert.objects.count()==1 and Alert.objects.count()==1 and SnmpReading.objects.count()==4
        count += 1
        print(f"SNMP probe ingest contracts: {count} comparisons passed")
        return count
    finally:
        if disconnected:
            post_save.connect(push_new_alert,sender=Alert)
        SnmpDevice.objects.all().delete()
        Alert.objects.all().delete()
        Agent.objects.all().delete()
        User.objects.filter(pk=51).delete()
        Role.objects.filter(pk=51).delete()
        seed()
