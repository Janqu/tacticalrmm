"""Inventory source/detail/history reads; tenant checks and no writes."""
import hashlib
import json
from datetime import datetime, timedelta, timezone
from urllib.parse import urlsplit


def run(seed, go_request, snapshot):
    from accounts.models import Role
    from agents.models import Agent
    from clients.models import Client, Site
    from django.core.cache import cache
    from qdt_inventory.models import Asset, AssetEvent, DeviceProfile
    from qdt_snmp.models import SnmpDevice
    from rest_framework.test import APIClient

    fixed=datetime(2024,1,2,3,4,5,123400,tzinfo=timezone.utc)
    count=0

    def cleanup():
        Asset.objects.all().delete();DeviceProfile.objects.all().delete()
        SnmpDevice.objects.all().delete();Agent.objects.all().delete()

    def setup():
        cleanup();seed()
        Client.objects.bulk_create([Client(id=51,name="Allowed"),Client(id=52,name="Hidden")])
        Site.objects.bulk_create([Site(id=51,client_id=51,name="Allowed"),Site(id=52,client_id=52,name="Hidden")])
        DeviceProfile.objects.bulk_create([DeviceProfile(id=51,client_id=51,name="Local",defaults={"RAM":"default","Unicode":"ä"}),DeviceProfile(id=52,client_id=52,name="Foreign")])
        Agent.objects.bulk_create([
            Agent(id=51,site_id=51,agent_id="inventory-agent-51",hostname="Alpha",plat="windows",last_seen=fixed,wmi_detail={"comp_sys":[{"Manufacturer":"QDT","Model":"Mock","PartOfDomain":True,"Domain":"example.test"}],"cpu":[{"Name":"Test CPU","NumberOfCores":4}],"bios":[{"SerialNumber":"BIOS"}]},total_ram=16),
            Agent(id=52,site_id=51,agent_id="inventory-agent-52",hostname="Zulu",plat="linux",last_seen=None),
            Agent(id=53,site_id=52,agent_id="inventory-agent-53",hostname="Hidden",plat="darwin"),
            Agent(id=54,site_id=51,agent_id="inventory-agent-54",hostname="Missing asset",plat="linux"),
        ])
        SnmpDevice.objects.bulk_create([
            SnmpDevice(id=51,site_id=51,name="Printer",ip="192.0.2.51",device_type="printer",last_seen=fixed),
            SnmpDevice(id=52,site_id=51,name="Switch",ip="192.0.2.52",device_type="switch",last_seen=fixed,switch_snapshot={"collected_at":"2024-01-01T00:00:00Z","incomplete":True,"ports":[{"index":1,"name":"Port 1","alias":"Desk","admin_status":1,"oper_status":7,"speed_mbps":1000,"in_octets":123456,"out_errors":0},{"index":2,"admin_status":99,"oper_status":99}],"poe_ports":[{"group":1,"port":1,"status":3}],"poe_power":[{"group":1,"watts":12.5}]}),
            SnmpDevice(id=53,site_id=52,name="Hidden",ip="192.0.2.53"),
            SnmpDevice(id=54,site_id=51,name="No asset",ip="192.0.2.54"),
        ])
        Asset.objects.bulk_create([
            Asset(id=51,site_id=51,agent_id=51,profile_id=51,inventory_number="A51",name="Agent",attributes={"RAM":"override"}),
            Asset(id=52,site_id=51,agent_id=52,inventory_number="A52",name="Linux"),
            Asset(id=53,site_id=51,snmp_device_id=51,inventory_number="A53",name="Printer"),
            Asset(id=54,site_id=51,snmp_device_id=52,inventory_number="A54",name="Switch"),
            Asset(id=55,site_id=52,agent_id=53,inventory_number="A55",name="Hidden"),
            Asset(id=56,site_id=51,snmp_device_id=53,inventory_number="A56",name="Foreign source"),
            Asset(id=57,site_id=51,profile_id=52,inventory_number="A57",name="Foreign profile"),
        ])
        AssetEvent.objects.bulk_create([AssetEvent(id=100+i,asset_id=51,actor_name=f"Operator {i}",changes={"name":{"before":None,"after":f"Änderung {i}"}}) for i in range(55)])
        AssetEvent.objects.update(timestamp=fixed)
        AssetEvent.objects.filter(pk=100).update(timestamp=fixed+timedelta(seconds=1))
        Asset.objects.update(created_at=fixed,updated_at=fixed)

    def scope(mode):
        role=Role.objects.get(pk=1);role.can_view_clients.clear();role.can_view_sites.clear()
        Role.objects.filter(pk=1).update(can_list_sites=mode!="denied",can_manage_sites=mode=="manage")
        if mode=="site":role.can_view_sites.add(51)
        if mode=="client":role.can_view_clients.add(51)
        if mode=="none":role.can_view_sites.add(1)
        cache.clear()

    def state():
        return {model._meta.db_table:list(model.objects.order_by("id").values()) for model in (Asset,AssetEvent,DeviceProfile,Agent,SnmpDevice)}

    def normalized(body):
        if isinstance(body,dict) and "results" in body:
            for key in ("next","previous"):
                if body.get(key):
                    value=urlsplit(body[key]);body[key]=value.path+("?"+value.query if value.query else "")
        return body

    paths=["/qdt_inventory/sources/?site=51","/qdt_inventory/sources/?site=52","/qdt_inventory/sources/?site=1",
        "/qdt_inventory/sources/","/qdt_inventory/sources/?site=nope","/qdt_inventory/sources/?site=-1","/qdt_inventory/sources/?site=999999999999999999999",
        "/qdt_inventory/sources/?site=5_1","/qdt_inventory/sources/?site=52&site=51",
        *[f"/qdt_inventory/from-agent/{id}/" for id in ("inventory-agent-51","inventory-agent-52","inventory-agent-53","inventory-agent-54","missing")],
        *[f"/qdt_inventory/from-snmp/{id}/" for id in (51,52,53,54,999)],
        *[f"/qdt_inventory/assets/{id}/history/" for id in (51,52,55,56,57,999)],
        "/qdt_inventory/assets/51/history/?page=2","/qdt_inventory/assets/51/history/?page=last","/qdt_inventory/assets/51/history/?page=3",
        "/qdt_inventory/assets/51/history/?page=0","/qdt_inventory/assets/51/history/?page=oops",
        "/qdt_inventory/assets/51/history/?page=","/qdt_inventory/assets/51/history/?page=%D9%A2",
        "/qdt_inventory/assets/51/history/?page=0_2","/qdt_inventory/assets/51/history/?page=-1",
        "/qdt_inventory/assets/51/history/?page=999999999999999999999"]
    try:
        setup()
        baseline=state()
        for user,mode in ((1,"all"),(2,"site"),(2,"client"),(2,"manage"),(2,"none"),(2,"denied"),(3,"all"),(4,"all"),(5,"all"),(6,"all")):
            scope(mode)
            client=APIClient();client.credentials(HTTP_AUTHORIZATION="Token "+hashlib.sha256(f"contract-user-{user}".encode()).hexdigest())
            for method in ("GET","HEAD"):
                for path in paths:
                    response=client.generic(method,path)
                    expected=(response.status_code,normalized(json.loads(response.content) if response.content else None))
                    status,body=go_request(method,path,user_id=user)
                    actual=(status,normalized(body))
                    assert actual==expected,(method,path,user,mode,expected,actual)
                    count+=1
            assert state()==baseline,"inventory reads changed data"
        print(f"Inventory source/history reads: {count} Django contracts passed")
        return count
    finally:
        cleanup();seed()
