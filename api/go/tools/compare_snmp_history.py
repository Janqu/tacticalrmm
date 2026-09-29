"""Actual Django history serializers and counter arithmetic, local fixtures only."""
from datetime import datetime, timedelta, timezone
from urllib.parse import urlencode
import json


def run(seed, go_request):
    from accounts.models import Role, User
    from agents.models import Agent
    from clients.models import Client, Site
    from django.core.cache import cache
    from qdt_snmp.models import SnmpDevice, SnmpReading
    from rest_framework.test import APIClient

    count = 0

    def setup():
        SnmpDevice.objects.all().delete()
        Agent.objects.all().delete()
        seed()
        Client.objects.bulk_create([Client(id=51, name="Hidden")])
        Site.objects.bulk_create([Site(id=51, client_id=51, name="Hidden")])
        SnmpDevice.objects.bulk_create([
            SnmpDevice(id=51, site_id=1, name="History", ip="192.0.2.1"),
            SnmpDevice(id=52, site_id=51, name="Hidden", ip="192.0.2.2"),
            SnmpDevice(id=53, site_id=1, name="Empty", ip="192.0.2.3"),
        ])
        Role.objects.filter(pk=1).update(can_list_sites=True)
        now = datetime.now(timezone.utc).replace(microsecond=123400)
        samples = []
        for days in (0, 1, 29, 30, 31, 364, 365, 366):
            samples.append((51, now-timedelta(days=days, seconds=60), "supply.black", float(days), None))
        samples.extend([
            (51,now-timedelta(minutes=2),"empty",None,None),
            (51,now-timedelta(minutes=3),"unicode.ä",-2.5,"Größe\n二"),
            (51,now+timedelta(hours=1),"future",3.5,""),
            (51,now-timedelta(minutes=5),"",0.0,"empty metric"),
            (52,now,"hidden",999.0,"must not leak"),
        ])
        # More than 36 months, so defaults/limits truncate *after* computing deltas.
        for index in range(45):
            year, month = divmod(2020*12+index,12)
            if index == 38:
                continue  # A gap invalidates the following month's volume.
            samples.append((51,datetime(year,month+1,15,tzinfo=timezone.utc),"pages.total",100.0+index*2.5,None))
        samples.extend([
            (51,datetime(2023,5,20,tzinfo=timezone.utc),"pages.total",1.0,None),
            (51,datetime(2023,5,21,tzinfo=timezone.utc),"pages.total",205.0,None),
            (51,datetime(2023,6,30,23,30,tzinfo=timezone.utc),"pages.total",208.5,None),
            (51,datetime(2023,7,1,0,15,tzinfo=timezone(timedelta(hours=1))),"pages.total",209.5,None),
            (51,datetime(2023,7,20,tzinfo=timezone.utc),"pages.total",213.0,None),
            (51,datetime(2023,8,20,tzinfo=timezone.utc),"pages.total",None,"ignored null"),
            (51,datetime(2023,9,20,tzinfo=timezone.utc),"pages.other",900000.0,None),
        ])
        for device,stamp,metric,value,text in samples:
            reading = SnmpReading.objects.create(device_id=device, metric=metric, value=value, text=text)
            SnmpReading.objects.filter(pk=reading.pk).update(timestamp=stamp)
        cache.clear()

    def compare(endpoint, query=None, pk=51, user=2, method="GET", headers=None):
        nonlocal count
        path = f"/qdt_snmp/devices/{pk}/{endpoint}/"
        if query is not None:
            path += "?"+urlencode(query, doseq=True)
        client = APIClient()
        if headers is None:
            client.force_authenticate(User.objects.get(pk=user))
        response = client.generic(method,path,**({"HTTP_"+k.upper().replace("-","_"):v for k,v in headers.items()} if headers is not None else {}))
        expected = (response.status_code,json.loads(response.content) if response.content else None)
        actual = go_request(method,path,user_id=user,headers=headers)
        assert actual == expected,(endpoint,query,pk,user,method,expected,actual)
        count += 1
        return actual

    try:
        setup()
        before = list(SnmpReading.objects.order_by("id").values())
        for endpoint,parameter,maximum in (("readings","days",365),("counters","months",36)):
            compare(endpoint)
            # Python's 4300-digit limit is unit-tested; such a URL exceeds the
            # native HTTP server's existing request-header limit first.
            for value in ("1",str(maximum),"0","-1",str(maximum+1),"", " ","+2","٢","１_２","1__2","1_0","1.0","1e1","bad","+","\u2003 2 \u2003","999999999999999999999999"):
                compare(endpoint,{parameter:value})
            compare(endpoint,[(parameter,"bad"),(parameter,"2")])
            compare(endpoint,[(parameter,"2"),(parameter,"bad")])
            for pk in (52,53,999,0):
                compare(endpoint,pk=pk)
            for user in (1,3,5):
                compare(endpoint,user=user)
            compare(endpoint,method="HEAD")
            compare(endpoint,{parameter:"bad"},method="HEAD")
            compare(endpoint,pk=52,method="HEAD")
            compare(endpoint,headers={})
        for metric in ("supply.black","empty","unicode.ä","future","","missing"):
            compare("readings",{"metric":metric,"days":365})
        compare("readings",[("metric","missing"),("metric","unicode.ä")])
        # The endpoint must not mutate historical rows or adopt a caller's timezone.
        assert before == list(SnmpReading.objects.order_by("id").values())
        body = compare("counters",{"months":1})[1]
        assert len(body)==1 and body[0]["month"]=="2023-09" and body[0]["pages"]==2
        Role.objects.filter(pk=1).update(can_list_sites=False)
        cache.clear()
        compare("readings")
        compare("counters")
        print(f"SNMP history: {count} Django reading/counter contracts passed")
        return count
    finally:
        SnmpDevice.objects.all().delete()
        Agent.objects.all().delete()
        seed()
