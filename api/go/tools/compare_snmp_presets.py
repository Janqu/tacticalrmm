"""SNMP preset writes: serializer, permissions and atomic database contracts."""
import copy
import json
from datetime import datetime


def run(seed, go_request):
    from accounts.models import Role, User
    from django.core.cache import cache
    from django.db import connection
    from qdt_snmp.models import SnmpDevicePreset
    from rest_framework.test import APIClient

    path = "/qdt_snmp/presets/"
    count = 0
    def setup(mode="allowed"):
        SnmpDevicePreset.objects.all().delete()
        seed()
        Role.objects.filter(pk=1).update(can_manage_sites=mode!="no-manage", can_edit_core_settings=mode!="no-core", can_list_sites=True)
        if mode == "no-role": User.objects.filter(pk=2).update(role=None)
        if mode == "role-super": Role.objects.filter(pk=1).update(is_superuser=True,can_manage_sites=False,can_edit_core_settings=False)
        if mode == "installer": User.objects.filter(pk=2).update(is_installer_user=True)
        SnmpDevicePreset.objects.bulk_create([SnmpDevicePreset(id=51,name="Existing",device_type="nas",metric_map={"load":{"oid":"1.2.3"}})])
        cache.clear()
    def state():
        return list(SnmpDevicePreset.objects.order_by("name","id").values("name","device_type","metric_map","thresholds"))
    def normalized(body):
        if isinstance(body,list): return [normalized(x) for x in body]
        body=copy.deepcopy(body)
        if isinstance(body,dict) and "created_time" in body:
            datetime.fromisoformat(body["created_time"].replace("Z","+00:00"))
            body["created_time"]="<created>"
            body["id"]="<generated>"
        return body
    def compare(label,method="POST",payload=None,mode="allowed",url=path,user=2):
        nonlocal count
        setup(mode)
        client=APIClient()
        if user is not None: client.force_authenticate(User.objects.get(pk=user))
        response=client.generic(method,url,json.dumps(payload) if payload is not None else b"",content_type="application/json")
        expected=(response.status_code,normalized(json.loads(response.content)))
        expected_state=state()
        setup(mode)
        actual=go_request(method,url,payload,user_id=user or 1,headers={} if user is None else None)
        actual=(actual[0],normalized(actual[1]))
        assert actual==expected,(label,expected,actual)
        assert state()==expected_state,(label,expected_state,state())
        count+=1
    try:
        valid={"name":" Printer defaults ","device_type":"printer"}
        for mode in ("allowed","no-manage","no-core","no-role","role-super","installer"):
            compare("create-"+mode,payload=valid,mode=mode)
            compare("delete-"+mode,method="DELETE",url=path+"51/",mode=mode)
        compare("anonymous-create",payload=valid,user=None)
        compare("anonymous-delete",method="DELETE",url=path+"51/",user=None)
        compare("superuser",payload=valid,mode="no-manage",user=1)
        for kind in ("printer","ups","switch","firewall","nas","server","other"):
            compare("kind-"+kind,payload=valid|{"device_type":kind,"id":1,"created_time":"not-a-date","unknown":"ignored"})
        for field,values in {
            "name":[None,"","   ",False,True,123,1.25,1e20,[],{},"x"*121,"Ω"*120,"a\x00b"],
            "device_type":[None,""," PRINTER ",False,True,2,1.5,[],["nas"],{}, {"x":True}],
            "metric_map":[None,[],"oops",1,{}, {"":{}},{"x"*101:{}},{"x":None},{"x":[]},{"x":{}},{"x":{"bad":1,"other":2}},{"x":{"oid":True}},{"x":{"oid":".1.2"}},{"x":{"oid":"١.٢"}},{"x":{"oid":"1.2","max_oid":"3"}},{"x":{"oid":"1.2","scale":False}},{"x":{"oid":"1.2","scale":None}},{"x":{"oid":"1.2","scale":0.5}}, {str(i):{"oid":"1.2"} for i in range(65)}],
            "thresholds":[None,[],"oops",{}, {"":{}},{"x":None},{"x":{}},{"x":{"bad":1}},{"x":{"direction":"above"}},{"x":{"warning":True}},{"x":{"error":None}},{"x":{"warning":20,"direction":"wrong"}},{"x":{"warning":20,"direction":None}},{"x":{"warning":20,"error":30}},{"x":{"warning":20,"error":10,"direction":"above"}},{"x":{"warning":20,"error":10}},{"x":{"warning":20,"error":30,"direction":"above"}},{"x":{"warning":0}}, {str(i):{"warning":1} for i in range(65)}],
        }.items():
            for i,value in enumerate(values): compare(f"{field}-{i}",payload=valid|{field:value})
        for payload in ({},{"name":"x"},{"device_type":"nas"},{"name":None,"device_type":None,"metric_map":[],"thresholds":[]},[],"wrong"):
            compare("required-and-shape-"+str(payload),payload=payload)
        # Custom presets are global: a role with both permissions need not have a site grant.
        compare("global-preset-delete",method="DELETE",url=path+"51/")
        compare("missing-delete",method="DELETE",url=path+"999999/")
        setup()
        before=state()
        with connection.cursor() as cursor:
            cursor.execute("ALTER TABLE qdt_snmp_snmpdevicepreset ADD CONSTRAINT preset_reject_test CHECK (name <> 'Rejected') NOT VALID")
        try:
            actual=go_request("POST",path,valid|{"name":"Rejected"},user_id=2)
            assert actual[0]==500 and state()==before,("database rollback",actual,state())
            count+=1
        finally:
            with connection.cursor() as cursor: cursor.execute("ALTER TABLE qdt_snmp_snmpdevicepreset DROP CONSTRAINT preset_reject_test")
        print(f"SNMP presets: {count} Django/write/rollback contracts passed")
        return count
    finally:
        SnmpDevicePreset.objects.all().delete()
        seed()
