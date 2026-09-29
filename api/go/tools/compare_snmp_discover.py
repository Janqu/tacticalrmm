"""SNMP discovery contracts against a disposable local NATS responder."""
import copy
import hashlib
import json
import threading
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone
from unittest.mock import AsyncMock, patch

from nats_fixture import responder


def run(seed, go_request, nats_url, redis_url):
    import pickle
    import redis
    lease_cache=redis.Redis.from_url(redis_url)
    lease_key=":1:qdt-snmp-probe-lock-1"
    from accounts.models import Role, User
    from agents.models import Agent
    from autotasks.models import AutomatedTask
    from clients.models import Client, Site
    from django.core.cache import cache
    from logs.models import AuditLog
    from qdt_snmp.models import SnmpDevice
    from rest_framework.test import APIClient

    subject = "go-snmp-discovery-agent-001"
    other = "go-snmp-discovery-agent-002"
    secret = "LOCAL-discovery-secret"
    command = {"site": 1, "ip": "192.0.2.51", "community": secret}
    path = "/qdt_snmp/discover/"
    count = 0

    def setup(change=lambda: None):
        SnmpDevice.objects.all().delete()
        Agent.objects.all().delete()
        seed()
        Client.objects.bulk_create([Client(id=51,name="Other")])
        Site.objects.bulk_create([Site(id=51,client_id=51,name="Other")])
        now = datetime.now(timezone.utc)
        Agent.objects.bulk_create([
            Agent(id=51,site_id=1,agent_id=subject,hostname="Probe",monitoring_type="server",last_seen=now),
            Agent(id=52,site_id=1,agent_id=other,hostname="Workstation",monitoring_type="workstation",last_seen=now),
            Agent(id=53,site_id=51,agent_id="go-snmp-discovery-foreign-003",hostname="Foreign",last_seen=now),
        ])
        SnmpDevice.objects.bulk_create([
            SnmpDevice(id=51,site_id=1,name="Allowed",ip="192.0.2.51",community=secret),
            SnmpDevice(id=52,site_id=51,name="Foreign",ip="192.0.2.52",community="DO-NOT-READ-FOREIGN"),
        ])
        Role.objects.filter(pk=1).update(can_manage_sites=True,can_run_scripts=True)
        role=Role.objects.get(pk=1)
        role.can_view_clients.clear();role.can_view_sites.clear()
        User.objects.filter(pk=6).update(role_id=1)
        cache.clear()
        lease_cache.delete(lease_key)
        change()
        AuditLog.objects.all().delete()

    def redact(value, token):
        if isinstance(value,str):
            return value.replace(token,"[redacted]")
        if isinstance(value,list):
            return [redact(x,token) for x in value]
        if isinstance(value,dict):
            return {key.replace(token,"[redacted]"):redact(item,token) for key,item in value.items()}
        return value

    def normalize_audits(rows):
        for row in rows:
            after=row["after_value"]
            if isinstance(after,dict) and isinstance(after.get("stdout"),str):
                try:
                    after["stdout"]=json.loads(after["stdout"])
                except ValueError:
                    pass
        return rows

    def audits():
        rows=list(AuditLog.objects.order_by("id").values("username","agent","agent_id","action","object_type","message","before_value","after_value"))
        for row in rows:
            assert secret not in json.dumps(row,ensure_ascii=False), "cleartext community in audit"
        return normalize_audits(rows)

    def compare(label, data=None, reply=None, change=lambda: None, user=1, target=subject, deviation=None):
        nonlocal count
        data=copy.deepcopy(command if data is None else data)
        reply={"retcode":0,"stdout":json.dumps({"model":"Local Printer","metric_map":{"supply.black":{"oid":"1.3.6.1"}}}),"stderr":""} if reply is None else reply
        setup(change)
        client=APIClient(raise_request_exception=False)
        client.credentials(HTTP_AUTHORIZATION="Token "+hashlib.sha256(f"contract-user-{user}".encode()).hexdigest())
        mock=AsyncMock(return_value=reply)
        with patch.object(Agent,"nats_cmd",mock):
            response=client.post(path,data,format="json")
        expected=(response.status_code,json.loads(response.content) if response.status_code<500 and response.content else None)
        expected_audits=audits() if deviation is None else []
        expected_payload=copy.deepcopy(mock.call_args.args[0]) if mock.called else None
        # Native audit masks the complete credential; Python retains its suffix.
        for row in expected_audits:
            row["before_value"]["script_args"][3]="[redacted]"
        token=str(data.get("community","public")).strip()
        if "•" in token and data.get("device")==51:
            token=secret
        if token:
            expected_audits=redact(expected_audits,token)
        setup(change)
        with responder(target,[reply]) as peer:
            actual=go_request("POST",path,data,user_id=user)
        if deviation is not None:
            assert actual[0]==deviation,(label,actual)
            assert len(peer.messages)==0,(label,"unsafe dispatch")
            assert audits()==[],(label,"unexpected audit")
        else:
            assert actual==expected,(label,expected,actual)
            actual_audits=audits()
            assert actual_audits==expected_audits,(label,"audit mismatch")
            assert peer.messages==([] if expected_payload is None else [expected_payload]),(label,"wire payload differs")
        assert lease_cache.get(lease_key) is None,(label,"probe lock retained")
        count+=1

    try:
        for label,body in [
            ("basic",command),
            ("defaults",{"site":1,"ip":"switch.example"}),
            ("explicit",dict(command,probe_agent=52)),
            ("masked",dict(command,community="••••cret",device=51)),
            ("ipv6",dict(command,ip="2001:db8::1")),
            ("trim-coerce",dict(command,site="1.0",port="161.0",community=42)),
            ("missing-site",{"ip":"192.0.2.1"}),
            ("missing-ip",{"site":1}),
            ("bad-host",dict(command,ip="--scan")),
            ("host-template",dict(command,ip="{{global.secret}}")),
            ("bad-community",dict(command,community="--flag")),
            ("template-community",dict(command,community="{{global.secret}}")),
            ("line-community",dict(command,community="line\nbreak")),
            ("null-community",dict(command,community=None)),
            ("empty-community",dict(command,community="")),
            ("long-community",dict(command,community="x"*256)),
            ("port-zero",dict(command,port=0)),
            ("port-overflow",dict(command,port=65536)),
            ("unknown-agent",dict(command,probe_agent=999)),
            ("foreign-agent",dict(command,probe_agent=53)),
            ("foreign-device",dict(command,community="••••",device=52)),
            ("unknown-device",dict(command,community="••••",device=999)),
        ]:
            compare(label,body,target=other if label=="explicit" else subject)
        for value in (True,False,0,0.0,[],{},1.0):
            compare("host-type",dict(command,ip=value))
        for reply in ["timeout","natsdown","weird",["wrong"],{"retcode":1,"stderr":"failed "+secret},
                      {"retcode":1,"stderr":"","stdout":"failed "+secret},
                      {"retcode":0,"stdout":"not JSON"},
                      {"retcode":0,"stdout":json.dumps({"nested":[secret,{"value":"prefix "+secret}]})},
                      {"retcode":0,"stdout":"null"},{"retcode":0,"stdout":json.dumps({"counter":18446744073709551615,"secret":secret})},{"stdout":"[1,true]"},{"retcode":"1","stderr":"string-code"}]:
            compare("reply-shape",reply=reply)
        compare("offline-default",change=lambda: Agent.objects.filter(site_id=1).update(last_seen=datetime.now(timezone.utc)-timedelta(days=1)))
        compare("explicit-offline-source",dict(command,probe_agent=51),change=lambda: Agent.objects.filter(pk=51).update(last_seen=None))
        def configured_offline():
            Agent.objects.filter(pk=51).update(last_seen=None)
            AutomatedTask.objects.bulk_create([AutomatedTask(name="QDT SNMP Poller",agent_id=51,enabled=False)])
        compare("configured-offline-no-fallback",change=configured_offline)
        for permission in ("can_manage_sites","can_run_scripts"):
            compare("permission-denied",user=2,change=lambda permission=permission: Role.objects.filter(pk=1).update(**{permission:False}))
        compare("site-scope-denied",user=2,change=lambda: Role.objects.get(pk=1).can_view_sites.add(51))
        compare("installer-denied",user=6,deviation=403)
        # Python validates the mask but never revalidates the resolved credential.
        for unsafe in ("--flag","{{global.secret}}","line\nbreak"):
            compare("stored-secret-validation",dict(command,community="••••",device=51),change=lambda unsafe=unsafe: SnmpDevice.objects.filter(pk=51).update(community=unsafe),deviation=400)
        # Escaped values and object keys are intentionally redacted more deeply.
        setup()
        tricky="sëcret\"key"
        data=dict(command,community=tricky)
        reply={"retcode":0,"stdout":json.dumps({tricky:[tricky]},ensure_ascii=True)}
        with responder(subject,[reply]):
            actual=go_request("POST",path,data)
        assert actual==(200,{"[redacted]":["[redacted]"]}),actual
        audit_json=json.dumps(list(AuditLog.objects.values()),default=str,ensure_ascii=False)
        assert tricky not in audit_json and "s\\u00ebcret" not in audit_json
        count+=1
        # A Django-held lock must block native execution, without deleting it.
        setup()
        lease_cache.set(lease_key,pickle.dumps(1),ex=130,nx=True)
        with responder(subject,[{"retcode":0,"stdout":"{}"}]) as peer:
            response=go_request("POST",path,command)
        assert response==(400,"another probe run is still in flight, wait for it") and peer.messages==[]
        assert pickle.loads(lease_cache.get(lease_key))==1
        count+=1
        # A second native worker sees the shared lock; an expired/replaced lock
        # must survive the old request's compare-token cleanup.
        setup()
        entered=threading.Event();release=threading.Event()
        def block(payload):
            entered.set()
            assert release.wait(8)
            return {"retcode":0,"stdout":"{}"}
        with responder(subject,[block]) as peer, ThreadPoolExecutor(max_workers=1) as pool:
            pending=pool.submit(go_request,"POST",path,command)
            assert entered.wait(5)
            assert 120 <= lease_cache.ttl(lease_key) <= 130
            try:
                blocked=go_request("POST",path,command)
                assert blocked==(400,"another probe run is still in flight, wait for it")
                lease_cache.set(lease_key,"replacement-owner",ex=130)
            finally:
                release.set()
            assert pending.result(timeout=10)==(200,{})
        assert len(peer.messages)==1 and lease_cache.get(lease_key)==b"replacement-owner"
        count+=1
        # Malformed wire is rejected with a safe response and a sanitized audit.
        setup()
        with responder(subject,[b"\xc1"]):
            response=go_request("POST",path,command)
        assert response==(400,"unexpected answer from the probe agent"),response
        count+=1
        print(f"SNMP discovery contracts: {count} comparisons passed")
        return count
    finally:
        lease_cache.delete(lease_key)
        lease_cache.close()
        cache.clear()
        SnmpDevice.objects.all().delete()
        Agent.objects.all().delete()
        seed()
