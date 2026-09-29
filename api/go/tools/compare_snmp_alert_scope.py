"""Native SNMP alert origin remains an independent tenant authorization boundary."""
from datetime import datetime,timezone


def run(seed,go_request):
    from accounts.models import Role
    from agents.models import Agent
    from alerts.models import Alert
    from clients.models import Client,Site
    from django.core.cache import cache
    from django.db import connection
    from qdt_snmp.models import SnmpAlert,SnmpDevice
    fixed=datetime(2026,9,25,tzinfo=timezone.utc)
    def setup(scope="site"):
        SnmpDevice.objects.all().delete()
        Alert.objects.all().delete()
        Agent.objects.all().delete()
        seed()
        Client.objects.bulk_create([Client(id=51,name="Hidden")])
        Site.objects.bulk_create([Site(id=51,client_id=51,name="Hidden")])
        Agent.objects.bulk_create([Agent(id=51,site_id=1,agent_id="snmp-origin-visible",hostname="Visible"),Agent(id=52,site_id=51,agent_id="snmp-origin-hidden",hostname="Hidden")])
        SnmpDevice.objects.bulk_create([SnmpDevice(id=51,site_id=1,name="Visible SNMP",ip="192.0.2.1"),SnmpDevice(id=52,site_id=51,name="Hidden SNMP",ip="192.0.2.2")])
        Alert.objects.bulk_create([
            Alert(id=51,message="agentless visible",severity="error"),
            Alert(id=52,message="agentless hidden",severity="error"),
            Alert(id=53,agent_id=51,message="visible fallback but hidden origin",severity="error"),
            Alert(id=54,agent_id=52,message="hidden fallback but visible origin",severity="error"),
            Alert(id=55,message="ordinary agentless",severity="warning"),
            Alert(id=56,agent_id=51,message="ordinary visible",severity="warning"),
            Alert(id=57,agent_id=52,message="ordinary hidden",severity="warning"),
            Alert(id=58,message="resolved visible origin",resolved=True,resolved_on=fixed,severity="error"),
            Alert(id=59,message="resolved hidden origin",resolved=True,resolved_on=fixed,severity="error"),
        ])
        Alert.objects.update(alert_time=fixed)
        for alert_id,device,site in ((51,51,1),(52,52,51),(53,52,51),(54,51,1),(58,51,1),(59,52,51)):
            with connection.cursor() as cursor:cursor.execute("INSERT INTO qdt_snmp_alert_context(alert_id,device_id,site_id) VALUES(%s,%s,%s)",[alert_id,device,site])
        SnmpAlert.objects.bulk_create([SnmpAlert(id=51,device_id=51,alert_id=51,metric="online",severity="error"),SnmpAlert(id=52,device_id=52,alert_id=52,metric="online",severity="error")])
        Role.objects.filter(pk=1).update(can_list_alerts=True,can_manage_alerts=scope!="readonly",can_list_sites=True,can_view_reports=True)
        role=Role.objects.get(pk=1)
        role.can_view_clients.clear();role.can_view_sites.clear()
        if scope in ("site","readonly"):role.can_view_sites.add(1)
        if scope=="client":role.can_view_clients.add(1)
        cache.clear()

    def state():return list(Alert.objects.order_by("id").values())
    def ids(body):return {row["id"] for row in body}
    count=0
    try:
        for scope in ("site","client"):
            setup(scope)
            for pk,expected in ((51,200),(52,403),(53,403),(54,403),(55,200),(56,200),(57,403),(58,200),(59,403)):
                status,body=go_request("GET",f"/alerts/{pk}/",user_id=2)
                assert status==expected,(scope,pk,status,body)
                count+=1
                status,body=go_request("HEAD",f"/alerts/{pk}/",user_id=2)
                assert status==expected and body is None,(scope,pk,status,body)
                count+=1
            for query,expected in (({}, {51,55,56,58}),({"clientFilter":[1]},{51,56,58}),({"clientFilter":[51]},set()),({"resolvedFilter":False},{51,55,56})):
                status,body=go_request("PATCH","/alerts/",query,user_id=2)
                assert status==200 and ids(body)==expected,(scope,query,status,body)
                count+=1
            status,body=go_request("PATCH","/alerts/",{"top":100},user_id=2)
            assert status==200 and body["alerts_count"]==3 and ids(body["alerts"])=={51,55,56},body
            count+=1
            before=state()
            for pk in (52,53,54,59):
                assert go_request("PUT",f"/alerts/{pk}/",{"type":"resolve"},user_id=2)[0]==403
                assert go_request("DELETE",f"/alerts/{pk}/",user_id=2)[0]==403
                assert go_request("PUT",f"/alerts/{pk}/",{"type":"snooze","snooze_days":2},user_id=2)[0]==403
                assert go_request("PUT",f"/alerts/{pk}/",{"type":"unsnooze"},user_id=2)[0]==403
                assert state()==before
                count+=4
            result=go_request("POST","/alerts/bulk/",{"bulk_action":"snooze","snooze_days":2,"alerts":list(range(51,60))},user_id=2)
            assert result[0]==200,result
            assert set(Alert.objects.filter(snoozed=True).values_list("id",flat=True))=={51,55,56,58}
            count+=1
            result=go_request("POST","/alerts/bulk/",{"bulk_action":"resolve","alerts":list(range(51,60))},user_id=2)
            assert result[0]==200,result
            assert set(Alert.objects.filter(resolved=True).values_list("id",flat=True))=={51,55,56,58,59}
            count+=1
        # Moving a device cannot reveal an alert whose origin belongs to another tenant.
        setup()
        SnmpDevice.objects.filter(pk=52).update(site_id=1)
        status,body=go_request("GET","/qdt_snmp/alerts/",user_id=2)
        assert status==200 and {row["device"] for row in body}=={51},body
        count+=1
        for user in (1,2):
            for template,wanted in (("health",{56}),("printers",{51})):
                status,body=go_request("GET",f"/qdt_reports/client/1/health/?template={template}",user_id=user)
                assert status==200 and ids(body["alerts"])==wanted,(user,template,status,body)
                count+=1
        # Recovery removes the open metric link; durable context still hides its alert.
        setup()
        SnmpAlert.objects.all().delete()
        Alert.objects.filter(pk__in=[51,52]).update(resolved=True,resolved_on=fixed)
        assert go_request("GET","/alerts/51/",user_id=2)[0]==200
        assert go_request("GET","/alerts/52/",user_id=2)[0]==403
        assert ids(go_request("PATCH","/alerts/",{},user_id=2)[1])=={51,55,56,58}
        count+=3
        # Deleting devices nulls provenance FKs, never the retained original site.
        SnmpDevice.objects.all().delete()
        with connection.cursor() as cursor:
            cursor.execute("SELECT count(*) FROM qdt_snmp_alert_context WHERE device_id IS NULL")
            assert cursor.fetchone()[0]==6
        for pk,expected in ((51,200),(52,403),(58,200),(59,403)):
            assert go_request("GET",f"/alerts/{pk}/",user_id=2)[0]==expected
            count+=1
        assert ids(go_request("PATCH","/alerts/",{"clientFilter":[1]},user_id=2)[1])=={51,56,58}
        count+=1
        # A later agent move cannot grant access to the unrelated SNMP origin.
        Agent.objects.filter(pk=52).update(site_id=1)
        assert go_request("GET","/alerts/54/",user_id=2)[0]==200
        assert go_request("GET","/alerts/53/",user_id=2)[0]==403
        count+=2
        # Deleted sites cannot turn retained agentless origins into unrestricted alerts.
        setup()
        SnmpDevice.objects.all().delete()
        Agent.objects.all().delete()
        Site.objects.filter(pk=51).delete()
        for method in ("GET","HEAD"):
            assert go_request(method,"/alerts/52/",user_id=2)[0]==403
            assert go_request(method,"/alerts/59/",user_id=2)[0]==403
            count+=2
        assert 52 not in ids(go_request("PATCH","/alerts/",{},user_id=2)[1])
        assert 59 not in ids(go_request("PATCH","/alerts/",{},user_id=2)[1])
        assert Alert.objects.filter(pk=52).exists()
        assert go_request("GET","/alerts/52/",user_id=1)[0]==403
        assert go_request("PUT","/alerts/52/",{"type":"resolve"},user_id=2)[0]==403
        count+=4
        setup("readonly")
        before=state()
        assert go_request("PUT","/alerts/51/",{"type":"resolve"},user_id=2)[0]==403
        assert go_request("POST","/alerts/bulk/",{"bulk_action":"resolve","alerts":[51]},user_id=2)[0]==403
        assert state()==before
        count+=2
        setup()
        assert ids(go_request("PATCH","/alerts/",{},user_id=1)[1])==set(range(51,60))
        assert go_request("DELETE","/alerts/51/",user_id=1)[0]==200
        with connection.cursor() as cursor:
            cursor.execute("SELECT count(*) FROM qdt_snmp_alert_context WHERE alert_id=51")
            assert cursor.fetchone()[0]==0
        count+=2
        print(f"SNMP alert origin: {count} native DB tenant/recovery/deletion security contracts passed")
    finally:
        SnmpDevice.objects.all().delete()
        Alert.objects.all().delete()
        Agent.objects.all().delete()
        seed()
