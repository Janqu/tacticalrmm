"""Owner-scoped report delivery CRUD against the actual Django views/models."""
import hashlib
import json
from datetime import datetime, time, timezone


def run(seed, go_request, snapshot):
    from accounts.models import Role
    from alerts.models import MatrixChannel
    from clients.models import Client, Site
    from django.core.cache import cache
    from django.db import connection
    from qdt_reports.models import ReportDelivery
    from qdt_reports.serializers import ConfigurationOptionsSerializer
    from rest_framework.test import APIClient

    fixed = datetime(2027, 1, 1, tzinfo=timezone.utc)
    base_config = {"template":"health","client_id":51,"sections":["summary","agents"]}
    validator = ConfigurationOptionsSerializer(data=base_config)
    validator.is_valid(raise_exception=True)
    config = dict(validator.validated_data)
    full = {"name":"Daily report","configuration":base_config,"recipients":["one@example.com"],
            "frequency":"daily","run_time":"08:30"}

    def setup(scope):
        ReportDelivery.objects.all().delete()
        MatrixChannel.objects.filter(name__startswith="delivery-contract").delete()
        seed()
        Client.objects.bulk_create([Client(id=51,name="Delivery client"),Client(id=52,name="Other delivery client")])
        Site.objects.bulk_create([Site(id=51,client_id=51,name="A"),Site(id=52,client_id=51,name="B"),Site(id=53,client_id=52,name="C")])
        MatrixChannel.objects.bulk_create([MatrixChannel(id=51,name="delivery-contract",homeserver="https://matrix.example",room_id="!test",token_key="test")])
        Role.objects.filter(pk=1).update(can_view_reports=scope!="denied",can_manage_reports=scope not in ("denied","reader"))
        Role.objects.get(pk=1).can_view_clients.clear()
        Role.objects.get(pk=1).can_view_sites.clear()
        if scope=="scoped":
            Role.objects.get(pk=1).can_view_sites.add(51)
        ReportDelivery.objects.bulk_create([
            ReportDelivery(id=51,owner_id=1,name="Admin plan",configuration=config,site_ids=[51,52],recipients=["a@example.com"],
                           frequency="weekly",run_time=time(9,0),timezone="UTC",weekday=4,month_day=15,next_run_at=fixed),
            ReportDelivery(id=52,owner_id=2,name="User plan",configuration=config,site_ids=[51],recipients=["b@example.com"],
                           frequency="daily",run_time=time(8,0),next_run_at=fixed),
        ])
        ReportDelivery.objects.get(pk=51).matrix_channels.add(51)
        with connection.cursor() as cursor:
            cursor.execute("SELECT setval(pg_get_serial_sequence('qdt_reports_reportdelivery','id'),1000)")
        cache.clear()

    def state():
        return {
            "rows":list(ReportDelivery.objects.order_by("id").values()),
            "channels":list(ReportDelivery.matrix_channels.through.objects.order_by("reportdelivery_id","matrixchannel_id").values_list("reportdelivery_id","matrixchannel_id")),
        }

    cases = [
        ("GET","/qdt_reports/deliveries/",None),
        ("HEAD","/qdt_reports/deliveries/",None),
        ("GET","/qdt_reports/deliveries/51/",None),
        ("GET","/qdt_reports/deliveries/52/",None),
        ("POST","/qdt_reports/deliveries/",full),
        ("POST","/qdt_reports/deliveries/",{**full,"matrix_channels":[51,51],"enabled":False,"frequency":"monthly","month_day":31,"timezone":"Australia/Lord_Howe"}),
        ("POST","/qdt_reports/deliveries/",{**full,"owner":2,"site_ids":[53],"last_status":"sent","next_run_at":"2000-01-01"}),
        ("PATCH","/qdt_reports/deliveries/51/",{"name":" Renamed ","matrix_channels":[]}),
        ("PATCH","/qdt_reports/deliveries/52/",{"enabled":False}),
        ("PATCH","/qdt_reports/deliveries/51/",{}),
        ("PUT","/qdt_reports/deliveries/51/",full),
        ("DELETE","/qdt_reports/deliveries/51/",None),
        ("DELETE","/qdt_reports/deliveries/52/",None),
        ("GET","/qdt_reports/deliveries/999/",None),
        ("POST","/qdt_reports/deliveries/",{}),
        ("POST","/qdt_reports/deliveries/",{**full,"name":"two\nlines"}),
        ("POST","/qdt_reports/deliveries/",{**full,"timezone":"Bad/Zone"}),
        ("POST","/qdt_reports/deliveries/",{**full,"run_time":"08:30:01"}),
        ("POST","/qdt_reports/deliveries/",{**full,"recipients":[]}),
        ("POST","/qdt_reports/deliveries/",{**full,"recipients":["bad"]}),
        ("POST","/qdt_reports/deliveries/",{**full,"weekday":7,"month_day":0}),
        ("POST","/qdt_reports/deliveries/",{**full,"matrix_channels":[999]}),
    ]
    count = 0
    try:
        for scope,user in [("unscoped",1),("unscoped",2),("scoped",2),("reader",2),("denied",2),("unscoped",6)]:
            for method,path,body in cases:
                setup(scope)
                client=APIClient(raise_request_exception=False)
                token=hashlib.sha256(f"contract-user-{user}".encode()).hexdigest()
                client.credentials(HTTP_AUTHORIZATION="Token "+token)
                response=client.generic(method,path,json.dumps(body) if body is not None else "",content_type="application/json")
                expected=(response.status_code,json.loads(response.content) if response.content else None)
                expected_state,expected_base=state(),snapshot()
                setup(scope)
                actual=go_request(method,path,body,user_id=user)
                assert actual==expected,(scope,user,method,path,body,expected,actual)
                assert state()==expected_state,(scope,method,path,expected_state,state())
                assert snapshot()==expected_base,"unexpected unrelated change"
                count+=1
        print(f"Report delivery contracts: {count} Django response/state comparisons passed")
    finally:
        ReportDelivery.objects.all().delete()
        MatrixChannel.objects.filter(name__startswith="delivery-contract").delete()
        seed()
