"""Inventory CSV export against Django, including tenant joins and formula cells."""
import hashlib
import json
import urllib.error
import urllib.request
from datetime import date


def run(seed, base):
    from accounts.models import Role
    from agents.models import Agent
    from clients.models import Client, Site
    from django.core.cache import cache
    from qdt_inventory.models import Asset, DeviceProfile
    from qdt_snmp.models import SnmpDevice
    from rest_framework.test import APIClient

    def token(user):
        return hashlib.sha256(f"contract-user-{user}".encode()).hexdigest()

    def setup():
        Asset.objects.all().delete()
        DeviceProfile.objects.all().delete()
        SnmpDevice.objects.all().delete()
        Agent.objects.all().delete()
        seed()
        Client.objects.bulk_create([Client(id=51,name="  =Client"),Client(id=52,name="Hidden")])
        Site.objects.bulk_create([Site(id=51,client_id=51,name="Site; A"),Site(id=52,client_id=52,name="Site B")])
        DeviceProfile.objects.bulk_create([DeviceProfile(id=51,client_id=51,name='"Quoted"'),DeviceProfile(id=52,client_id=52,name="Hidden")])
        Agent.objects.bulk_create([Agent(id=51,site_id=51,agent_id="export-visible"),Agent(id=52,site_id=52,agent_id="export-hidden")])
        SnmpDevice.objects.bulk_create([SnmpDevice(id=51,site_id=51,name="SNMP",ip="192.0.2.1"),SnmpDevice(id=52,site_id=52,name="Hidden",ip="192.0.2.2")])
        Asset.objects.bulk_create([
            Asset(id=51,site_id=51,profile_id=51,inventory_number="A-51",name="ordinary",manufacturer="\tVendor",model_name="\x1c+Model",serial_number="-Serial",location="@Room",assigned_to="  leading space",purchase_date=date(2020,1,2),warranty_until=date(2026,9,25)),
            Asset(id=52,site_id=51,inventory_number="=52",name='Unicode ä; "quote"\rinside\nline',assigned_to="\rleading",maintenance_due=date(2027,3,31),category="printer",state="repair"),
            Asset(id=53,site_id=52,inventory_number="B-53",name="hidden"),
            Asset(id=54,site_id=51,agent_id=52,inventory_number="B-54",name="foreign agent"),
            Asset(id=55,site_id=51,snmp_device_id=52,inventory_number="B-55",name="foreign SNMP"),
            Asset(id=56,site_id=51,profile_id=52,inventory_number="B-56",name="foreign profile"),
            Asset(id=57,site_id=51,agent_id=51,inventory_number="B-57",name="local agent"),
            Asset(id=58,site_id=51,snmp_device_id=51,inventory_number="B-58",name="local SNMP"),
        ] + [Asset(id=i,site_id=51,inventory_number=f"Z-{i}",name=f"Large {i}") for i in range(100,155)])

    def scope(mode):
        role=Role.objects.get(pk=1)
        role.can_view_clients.clear()
        role.can_view_sites.clear()
        Role.objects.filter(pk=1).update(can_list_sites=mode!="denied",can_manage_sites=mode=="manage")
        if mode=="site":role.can_view_sites.add(51)
        if mode=="client":role.can_view_clients.add(51)
        if mode=="none":role.can_view_sites.add(1)
        cache.clear()

    def request_go(method,path,user):
        request=urllib.request.Request(base+path,method=method,headers={"Authorization":"Token "+token(user)})
        try:response=urllib.request.urlopen(request,timeout=30)
        except urllib.error.HTTPError as error:response=error
        with response:
            body=response.read()
            if response.status>=400:body=json.loads(body)
            return response.status,body,response.headers.get("Content-Type"),response.headers.get("Content-Disposition")

    count=0
    try:
        setup()
        before=list(Asset.objects.order_by("id").values())
        for user,mode in ((1,"all"),(5,"all"),(2,"all"),(2,"site"),(2,"client"),(2,"manage"),(2,"none"),(2,"denied"),(3,"all"),(6,"all")):
            scope(mode)
            for query in ("","?site=51","?profile=51","?category=printer&state=repair","?search=%25","?search=local","?page=99"):
                path="/qdt_inventory/export/"+query
                client=APIClient()
                client.credentials(HTTP_AUTHORIZATION="Token "+token(user))
                response=client.get(path)
                body=json.loads(response.content) if response.status_code>=400 else response.content
                actual=request_go("GET",path,user)
                assert actual[:2]==(response.status_code,body),(user,mode,path,response.status_code,body,actual)
                if response.status_code==200:
                    assert actual[2:]==(response.get("Content-Type"),response.get("Content-Disposition")),actual
                count+=1
        scope("all")
        for query in ("?site=bad","?profile=bad","?site=0","?site=999","?site=51&site=52","?search=Unicode","?search=ordinary","?search=%20%20local%20%20","?search=_"):
            path="/qdt_inventory/export/"+query
            client=APIClient()
            client.credentials(HTTP_AUTHORIZATION="Token "+token(1))
            response=client.get(path)
            body=json.loads(response.content) if response.status_code>=400 else response.content
            assert request_go("GET",path,1)[:2]==(response.status_code,body),query
            count+=1
        actual=request_go("HEAD","/qdt_inventory/export/",1)
        assert actual==(200,b"","text/csv; charset=utf-8",'attachment; filename="inventar.csv"'),actual
        count+=1
        assert list(Asset.objects.order_by("id").values())==before,"Export changed database"
        print(f"Inventory export: {count} Django byte/header/scope contracts passed")
    finally:
        Asset.objects.all().delete()
        DeviceProfile.objects.all().delete()
        SnmpDevice.objects.all().delete()
        Agent.objects.all().delete()
        seed()
