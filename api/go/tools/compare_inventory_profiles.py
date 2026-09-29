"""Profile CRUD parity, tenant permissions and optimistic concurrency."""
import hashlib
import json
from concurrent.futures import ThreadPoolExecutor


def run(seed, go_request):
    from accounts.models import Role
    from clients.models import Client, Site
    from django.core.cache import cache
    from django.db import connection
    from qdt_inventory.models import Asset, AssetEvent, DeviceProfile
    from rest_framework.test import APIClient

    def clean(value):
        if isinstance(value, dict):
            return {key: clean(item) for key, item in value.items() if key != "updated_at"}
        if isinstance(value, list):
            return [clean(item) for item in value]
        return value

    def setup(scope="all", assigned=False):
        Asset.objects.all().delete()
        DeviceProfile.objects.all().delete()
        seed()
        Client.objects.bulk_create([Client(id=51, name="Profiles"), Client(id=52, name="Hidden")])
        Site.objects.bulk_create([Site(id=51, client_id=51, name="First"), Site(id=52, client_id=51, name="Second"), Site(id=53, client_id=52, name="Third")])
        DeviceProfile.objects.bulk_create([
            DeviceProfile(id=51, client_id=51, name="Alpha", defaults={"owner":"original"}),
            DeviceProfile(id=52, client_id=51, name="Beta", category="printer"),
            DeviceProfile(id=53, client_id=52, name="Other"),
        ])
        if assigned:
            Asset.objects.bulk_create([Asset(id=51, site_id=51, profile_id=51, inventory_number="profile-asset", name="Assigned")])
        Role.objects.filter(pk=1).update(can_manage_sites=scope!="view", can_list_sites=scope!="denied")
        role=Role.objects.get(pk=1)
        role.can_view_clients.clear()
        role.can_view_sites.clear()
        if scope=="denied":
            Role.objects.filter(pk=1).update(can_manage_sites=False)
        elif scope=="partial":
            role.can_view_sites.add(51)
        elif scope=="client":
            role.can_view_clients.add(51)
        elif scope=="both":
            role.can_view_sites.add(51,52)
        with connection.cursor() as cursor:
            cursor.execute("SELECT setval(pg_get_serial_sequence('qdt_inventory_deviceprofile','id'),100,false)")
        cache.clear()

    def state():
        return clean(list(DeviceProfile.objects.order_by("id").values())), list(AssetEvent.objects.values())

    def django(method,path,data,user):
        client=APIClient()
        token=hashlib.sha256(f"contract-user-{user}".encode()).hexdigest()
        client.credentials(HTTP_AUTHORIZATION="Token "+token)
        response=client.generic(method,path,json.dumps(data) if data is not None else None,content_type="application/json")
        return response.status_code,json.loads(response.content) if response.content else None

    count=0
    def compare(method,path,data=None,user=1,scope="all",assigned=False):
        nonlocal count
        setup(scope,assigned)
        expected=django(method,path,data,user)
        expected_state=state()
        setup(scope,assigned)
        actual=go_request(method,path,data,user_id=user)
        assert clean(list(actual))==clean(list(expected)), (method,path,data,user,scope,expected,actual)
        assert state()==expected_state,(method,path,data,expected_state,state())
        count+=1

    base="/qdt_inventory/profiles/"
    try:
        for user,scope in ((1,"all"),(5,"all"),(2,"all"),(2,"partial"),(2,"client"),(2,"both"),(2,"view"),(2,"denied"),(3,"all"),(6,"all")):
            compare("GET",base,user=user,scope=scope)
            compare("GET",base+"51/",user=user,scope=scope)
            compare("POST",base,{"client":51,"name":"New"},user,scope)
            compare("PATCH",base+"51/",{"expected_version":1,"notes":"updated"},user,scope)
        for path in (base+"0/",base+"53/",base+"999/"):
            compare("GET",path,user=2,scope="partial")
            compare("PATCH",path,{"expected_version":1,"notes":"hidden"},2,"partial")
        for data in ({}, {"client":51}, {"name":"Missing"}, {"client":999,"name":"Unknown"},
                     {"client":None,"name":None}, {"client":True,"name":[]},
                     {"client":51,"name":"Alpha"}, {"client":51,"name":" "},
                     {"client":"51","name":" Trimmed ","notes":" text ","defaults":{"a":"b"}},
                     {"client":51,"name":123,"category":"printer"},
                     {"client":51,"name":"new","category":"bogus"},
                     {"client":51,"name":"new","manufacturer":"x"*121},
                     {"client":51,"name":"new","defaults":[]},
                     {"client":51,"name":"new","defaults":None},
                     {"client":51,"name":"new","defaults":{" name":"x"}},
                     {"client":51,"name":"new","defaults":{"name":3}},
                     {"client":51,"name":"new","defaults":{str(i):"v" for i in range(51)}},
                     {"client":51,"name":"new","documentation_url":"https://example.com/docs"},
                     {"client":51,"name":"new","documentation_url":"ftp://user:pass@example.com/a"},
                     {"client":51,"name":"new","documentation_url":"invalid"},
                     {"client":51,"name":"new","version":99,"expected_version":7,"updated_at":"ignored","id":99},
                     {"client":51,"name":"new","expected_version":0}):
            compare("POST",base,data)
        for url in ("http://localhost/a", "HTTP://EXAMPLE.COM", "http://[::1]:80/a", "http://example.com:123456", "http://example.com:", "http://example.123", "https://münchen.de/docs", "https://example.com/a\u00a0b"):
            compare("POST",base,{"client":51,"name":"URL", "documentation_url":url})
        for data in ({"expected_version":-1}, {"expected_version":2147483648}, {}, {"notes":"no expected"}, {"expected_version":2}, {"expected_version":None},
                     {"expected_version":"1.0","defaults":{}}, {"expected_version":0},
                     {"expected_version":1,"name":"Beta"}, {"expected_version":1,"client":52},
                     {"expected_version":1,"category":"printer"},
                     {"expected_version":1,"notes":"","version":300},
                     {"expected_version":1,"documentation_url":""}):
            compare("PATCH",base+"51/",data)
        compare("PATCH",base+"51/",{"expected_version":1,"category":"printer"},assigned=True)
        compare("PATCH",base+"51/",{"expected_version":1,"defaults":{"owner":"changed"}},assigned=True)
        compare("PUT",base+"51/",{"expected_version":1})
        compare("PUT",base+"51/",{"expected_version":1,"name":"Replaced","client":51})
        for user,scope in ((1,"all"),(2,"view"),(6,"all")):
            compare("DELETE",base+"51/",{},user,scope)
        setup()
        with ThreadPoolExecutor(max_workers=2) as executor:
            results=list(executor.map(lambda index:go_request("PATCH",base+"51/",{"expected_version":1,"notes":str(index)}),range(2)))
        assert sorted(result[0] for result in results)==[200,409],results
        assert DeviceProfile.objects.get(pk=51).version==2 and not AssetEvent.objects.exists()
        count+=1
        print(f"Inventory profiles: {count} Django/state/concurrency contracts passed")
    finally:
        Asset.objects.all().delete()
        DeviceProfile.objects.all().delete()
        seed()
