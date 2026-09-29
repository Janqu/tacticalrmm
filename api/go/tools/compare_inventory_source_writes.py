"""Create/link/import inventory sources with real Django state and audit parity."""
import hashlib
import json
from concurrent.futures import ThreadPoolExecutor


def run(seed,go_request):
    from accounts.models import Role
    from agents.models import Agent
    from clients.models import Client, Site
    from django.core.cache import cache
    from django.db import connection
    from qdt_inventory.models import Asset, AssetEvent
    from qdt_snmp.models import SnmpDevice
    from rest_framework.test import APIClient

    def setup(mode="all",existing=False,conflict=False):
        Asset.objects.all().delete()
        SnmpDevice.objects.all().delete()
        Agent.objects.all().delete()
        seed()
        Client.objects.bulk_create([Client(id=51,name="Source client")])
        Site.objects.bulk_create([Site(id=51,client_id=51,name="Visible"),Site(id=52,client_id=51,name="Hidden")])
        Agent.objects.bulk_create([
            Agent(id=51,site_id=51,agent_id="source-windows",hostname="Windows",plat="windows",monitoring_type="server",wmi_detail={"bios":[{"SerialNumber":"BIOS-51"}]}),
            Agent(id=52,site_id=51,agent_id="source-linux",hostname="Linux",plat="linux",monitoring_type="workstation",wmi_detail={"serialnumber":"LINUX-52"}),
            Agent(id=53,site_id=52,agent_id="source-hidden",hostname="Hidden",plat="linux"),
        ])
        SnmpDevice.objects.bulk_create([
            SnmpDevice(id=51,site_id=51,name="Printer",ip="192.0.2.1",device_type="printer",serial="SNMP-serial"),
            SnmpDevice(id=52,site_id=51,name="Switch",ip="192.0.2.2",device_type="switch",switch_snapshot={"collected_at":"2026-09-25T12:00:00Z","incomplete":False,"ports":[{"index":1,"name":"port1","admin_status":1,"oper_status":2}],"poe_ports":[],"poe_power":[]}),
            SnmpDevice(id=53,site_id=52,name="Hidden",ip="192.0.2.3",device_type="ups"),
        ])
        if existing:
            Asset.objects.bulk_create([Asset(id=51,site_id=51,agent_id=51,inventory_number="original-agent",name="User name",category="server",version=4),Asset(id=52,site_id=51,snmp_device_id=51,inventory_number="original-snmp",name="User printer",category="printer",version=7)])
        if conflict:
            Asset.objects.bulk_create([Asset(id=61,site_id=51,inventory_number="PC-51",name="Number conflict"),Asset(id=62,site_id=51,inventory_number="SNMP-52",name="SNMP conflict")])
        role=Role.objects.get(pk=1)
        role.can_view_clients.clear()
        role.can_view_sites.clear()
        Role.objects.filter(pk=1).update(can_manage_sites=mode!="readonly",can_list_sites=True)
        if mode=="site":role.can_view_sites.add(51)
        if mode=="denied":Role.objects.filter(pk=1).update(can_manage_sites=False,can_list_sites=False)
        with connection.cursor() as cursor:
            for table in ("qdt_inventory_asset","qdt_inventory_assetevent"):
                cursor.execute(f"SELECT setval(pg_get_serial_sequence('{table}','id'),100,false)")
        cache.clear()

    def normalize(value):
        if isinstance(value,dict):return {key:normalize(item) for key,item in value.items() if key not in ("created_at","updated_at","timestamp")}
        if isinstance(value,list):return [normalize(item) for item in value]
        return value

    def state():
        return normalize(list(Asset.objects.order_by("id").values())),normalize(list(AssetEvent.objects.order_by("id").values()))

    def django(path,data,user):
        client=APIClient()
        client.credentials(HTTP_AUTHORIZATION="Token "+hashlib.sha256(f"contract-user-{user}".encode()).hexdigest())
        response=client.post(path,data,format="json")
        return response.status_code,json.loads(response.content) if response.content else None

    count=0
    def compare(path,data=None,user=1,mode="all",existing=False,conflict=False):
        nonlocal count
        setup(mode,existing,conflict)
        expected=django(path,data or {},user)
        expected_state=state()
        setup(mode,existing,conflict)
        actual=go_request("POST",path,data or {},user_id=user)
        assert normalize(list(actual))==normalize(list(expected)),(path,data,user,mode,expected,actual)
        assert state()==expected_state,(path,expected_state,state())
        count+=1

    prefix="/qdt_inventory/"
    try:
        for user,mode in ((1,"all"),(5,"all"),(2,"all"),(2,"site"),(2,"readonly"),(2,"denied"),(3,"all"),(6,"all")):
            for endpoint in ("from-agent/source-windows/","from-snmp/51/","import/"):
                compare(prefix+endpoint,{"site":51},user,mode)
        for endpoint in ("from-agent/source-windows/","from-agent/source-linux/","from-snmp/51/","from-snmp/52/","import/"):
            compare(prefix+endpoint,{"site":51},existing=True)
            compare(prefix+endpoint,{"site":51},conflict=True)
        for endpoint in ("from-agent/source-hidden/","from-agent/missing/","from-snmp/53/","from-snmp/0/","from-snmp/999/"):
            compare(prefix+endpoint,user=2,mode="site")
        for data in ({},{"site":None},{"site":0},{"site":-1},{"site":"bad"},{"site":999},{"site":"51.0"}):
            compare(prefix+"import/",data)
        compare(prefix+"import/",{"site":52},2,"site")
        for endpoint in ("from-agent/source-windows/","from-snmp/51/"):
            setup()
            with ThreadPoolExecutor(max_workers=2) as executor:
                results=list(executor.map(lambda _:go_request("POST",prefix+endpoint,{}),range(2)))
            assert sorted(r[0] for r in results)==[200,201],results
            assert results[0][1]["id"]==results[1][1]["id"] and Asset.objects.count()==1 and AssetEvent.objects.count()==1
            count+=1
        setup()
        with ThreadPoolExecutor(max_workers=2) as executor:
            results=list(executor.map(lambda _:go_request("POST",prefix+"import/",{"site":51}),range(2)))
        assert all(r[0]==200 for r in results) and sum(r[1]["created"] for r in results)==4,results
        assert Asset.objects.count()==AssetEvent.objects.count()==4
        count+=1
        # Audit failure rolls back its source asset while successful siblings survive.
        setup()
        with connection.cursor() as cursor:
            cursor.execute("ALTER TABLE qdt_inventory_assetevent ADD CONSTRAINT source_event_failure CHECK(changes->'inventory_number'->>'after' <> 'PC-51') NOT VALID")
        try:
            result=go_request("POST",prefix+"import/",{"site":51})
            assert result==(200,{"created":3,"already_linked":0,"conflicts":["PC-51"]}),result
            assert not Asset.objects.filter(inventory_number="PC-51").exists() and AssetEvent.objects.count()==3
        finally:
            with connection.cursor() as cursor:cursor.execute("ALTER TABLE qdt_inventory_assetevent DROP CONSTRAINT source_event_failure")
        count+=1
        print(f"Inventory source writes: {count} Django/state/concurrency/rollback contracts passed")
    finally:
        Asset.objects.all().delete()
        SnmpDevice.objects.all().delete()
        Agent.objects.all().delete()
        seed()
