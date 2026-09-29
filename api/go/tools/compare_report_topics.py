"""Compare native topic previews and archived snapshots with Django."""
import hashlib
import json
from datetime import datetime, timedelta, timezone
from urllib.parse import urlencode


def run(seed, go_request, snapshot):
    from accounts.models import Role
    from agents.models import Agent
    from clients.models import Site
    from django.core.cache import cache
    from qdt_reports.models import ReportRun
    from rest_framework.test import APIClient
    from software.models import InstalledSoftware
    from qdt_inventory.models import Asset, DeviceProfile
    from qdt_snmp.models import SnmpDevice

    Agent.objects.all().delete()
    seed()
    Site.objects.bulk_create([Site(id=2, name="Hidden site", client_id=1)])
    past = datetime(2020, 1, 1, 12, 0, 0, 123400, tzinfo=timezone.utc)
    future = datetime(2099, 1, 1, tzinfo=timezone.utc)
    disks = [
        {"device": "C:", "percent": 90, "free": "10 GB", "total": "100 GB"},
        {"device": "D:", "percent": "95.125", "free": "5 GB", "total": "100 GB"},
        {"device": "invalid", "percent": True}, {"percent": "NaN"},
        {"percent": -1}, {"percent": 101}, {"percent": "1__0"},
        {"device": "unicode", "percent": "９９.５"},
        {"device": "underscores", "percent": "9_9"},
    ]
    agents = []
    for i, (ram, volumes, reboot, seen) in enumerate([
        (4, disks, True, past), (8, {}, False, future), (0, None, True, None),
        (None, [None, 1], False, past), (-1, {"z": disks[1], "a": disks[0]}, True, past),
        (16, [{"percent": 100}], False, future),
    ], 51):
        agents.append(Agent(id=i, agent_id=f"report-topic-{i}", hostname=f"Host-{100-i}",
                            site_id=2 if i==56 else 1, total_ram=ram, disks=volumes,
                            needs_reboot=reboot, last_seen=seen, operating_system="Linux" if i%2 else None,
                            monitoring_type="server" if i%2 else "workstation", plat="linux"))
    Agent.objects.bulk_create(agents)
    InstalledSoftware.objects.bulk_create([
        InstalledSoftware(agent_id=51, software=[
            {"name": "Straße", "version": 2.0, "publisher": True, "install_date": None},
            {"name": "STRASSE", "version": "1", "publisher": "Publisher"},
            {"name": "Alpha", "version": None}, {"name": 4}, None]),
        InstalledSoftware(agent_id=52, software=[]),
        InstalledSoftware(agent_id=53, software={"invalid": True}),
        InstalledSoftware(agent_id=54, software=[{"name": "αΣς", "version": False}]),
        InstalledSoftware(agent_id=55, software=[{"name": "same", "version": "v"}] * 5005),
        InstalledSoftware(agent_id=56, software=[{"name": "Hidden site application"}]),
    ])
    seed_printers()
    seed_inventory()
    count = 0

    def normalize(value):
        if isinstance(value, str) and value.startswith("Auswertungszeitraum: "):
            return "Auswertungszeitraum: <dynamic> (" + value.split(" (", 1)[1]
        if isinstance(value, list):
            return [normalize(item) for item in value]
        if isinstance(value, dict):
            return {key: normalize(item) for key, item in value.items()
                    if key not in ("generated_at", "patch_since", "created_at")}
        return value

    try:
        for user, scope in [(1, "admin"), (2, "all"), (2, "site"), (2, "denied")]:
            role = Role.objects.get(pk=1)
            role.can_view_reports = scope != "denied"
            role.can_manage_reports = scope != "denied"
            role.save()
            role.can_view_clients.clear()
            role.can_view_sites.clear()
            if scope == "site":
                role.can_view_sites.add(1)
            cache.clear()
            client = APIClient(raise_request_exception=False)
            token = hashlib.sha256(f"contract-user-{user}".encode()).hexdigest()
            client.credentials(HTTP_AUTHORIZATION="Token " + token)
            for template in ("software", "low_ram", "low_disk", "reboots", "offline", "printers", "inventory"):
                queries = [{"template": template}, {"template": template, "site_id": 2},
                           {"template": template, "monitoring_type": "workstation"}]
                if template == "software":
                    queries += [{"template": template, "software_query": q} for q in ("strasse", "ΣΣ", "no matches")]
                if template == "printers":
                    queries += [{"template": template, "patch_days": days} for days in (1, 365)]
                if template == "inventory":
                    queries += [{"template": template, "ram_below_gb": 32},
                                {"template": template, "disk_free_below_percent": 50},
                                {"template": template, "site_id": 3}]
                for query in queries:
                    path = "/qdt_reports/client/1/health/?" + urlencode(query)
                    response = client.get(path)
                    expected = response.status_code, normalize(json.loads(response.content))
                    before = snapshot()
                    status, body = go_request("GET", path, user_id=user)
                    actual = status, normalize(body)
                    assert actual == expected, (scope, query, expected, actual)
                    assert json.dumps(actual, sort_keys=True) == json.dumps(expected, sort_keys=True), "numeric representation differs"
                    assert snapshot() == before, "read mutated state"
                    count += 1
                body = {"name": "Topic report", "configuration": {"template": template,
                        "client_id": 1, "sections": ["summary", "recommendations", "agents", "alerts"]}}
                response = client.post("/qdt_reports/runs/", body, format="json")
                expected = normalize(json.loads(response.content))
                status, actual = go_request("POST", "/qdt_reports/runs/", body, user_id=user)
                actual = normalize(actual)
                if status == 201 and response.status_code == 201:
                    actual.pop("id")
                    expected.pop("id")
                assert (status, actual) == (response.status_code, expected), (scope, template, expected, actual)
                assert json.dumps(actual, sort_keys=True) == json.dumps(expected, sort_keys=True), "archive numeric representation differs"
                count += 1
        print(f"Report topics: {count} Django preview/archive comparisons passed")
    finally:
        ReportRun.objects.all().delete()
        Asset.objects.all().delete()
        DeviceProfile.objects.all().delete()
        SnmpDevice.objects.all().delete()
        Agent.objects.all().delete()
        seed()


def seed_printers():
    from clients.models import Client
    from qdt_inventory.models import Asset, DeviceProfile
    from qdt_snmp.models import SnmpAlert, SnmpDevice, SnmpReading

    now = datetime.now(timezone.utc).replace(microsecond=123400)
    Client.objects.bulk_create([Client(id=2, name="Other client")])
    DeviceProfile.objects.bulk_create([
        DeviceProfile(id=51, client_id=1, name="Printer profile", defaults={"Long key": "default", "X": "overridden", "List": [1, None, "Unknown printer"]}),
        DeviceProfile(id=52, client_id=2, name="Secret profile"),
    ])
    SnmpDevice.objects.bulk_create([
        SnmpDevice(id=i, site_id=2 if i==56 else 1, name=f"Printer-{i}", ip=f"192.0.2.{i}",
                   device_type="printer", last_seen=now if i%2 else None, last_error="unreachable" if i==52 else "",
                   enabled=i!=55, model_name="Model", serial="serial",
                   metric_map={"pages.total": {}, "tray.paper": {}, "custom.level": {"max_oid": "1.2"}},
                   thresholds={"supply.black": None, "supply.": {"warning": 40, "error": 15},
                               "custom.": {"warning": 50, "error": 80, "direction": "above"}})
        for i in range(51, 57)
    ] + [SnmpDevice(id=57, site_id=1, name="Not a printer", ip="192.0.2.57", device_type="ups")])
    Asset.objects.bulk_create([
        Asset(id=51, site_id=1, snmp_device_id=51, profile_id=51, inventory_number="P51", name="Printer record",
              purchase_date=now.date(), attributes={"X": "override", "New": False, "Object": {}, "List": ["a", ["b", None]]}),
        Asset(id=52, site_id=2, snmp_device_id=52, inventory_number="P52", name="WRONG SITE MUST NOT LEAK"),
        Asset(id=53, site_id=1, snmp_device_id=53, profile_id=52, inventory_number="P53", name="WRONG CLIENT MUST NOT LEAK"),
    ])
    def readings(device, metric, values, days=None):
        days = days or list(range(len(values), 0, -1))
        # auto_now_add replaces bulk-created timestamps; update each exact sample.
        for day, value in zip(days, values):
            row = SnmpReading.objects.create(device_id=device, metric=metric, value=value)
            SnmpReading.objects.filter(pk=row.pk).update(timestamp=now-timedelta(days=day))

    readings(51, "pages.total", [100, 150, 200])
    readings(51, "pages.color", [10, 25])
    readings(51, "pages.total", [99999], [-1])  # future is never included
    readings(51, "supply.black", [90, 70, None, 20, 30, -1, 5])
    readings(51, "supply.cyan", [40, 20, 15])
    readings(51, "supply.bad", [None, -1, 101])
    readings(51, "custom.level", [90])
    readings(51, "tray.paper", [200])
    readings(52, "pages.total", [100, 50, 200])  # hidden mid-interval reset
    readings(53, "pages.total", [100, None, 200])
    readings(54, "pages.total", [100, 200], [2, 2])  # same time cannot form interval
    readings(55, "pages.total", [100])
    readings(55, "supply.black", [50, 80], [60, 59])  # latest outside normal lookback
    readings(57, "pages.total", [1, 9999])
    SnmpAlert.objects.bulk_create([SnmpAlert(device_id=51, metric=f"alert-{i}", severity="warning") for i in range(502)])
    SnmpAlert.objects.update(created_time=now)


def seed_inventory():
    from agents.models import Agent
    from clients.models import Site
    from qdt_inventory.models import Asset

    Site.objects.bulk_create([Site(id=3, client_id=1, name="Empty site")])
    records = {
        "cpu": [{"Name": "Test CPU", "NumberOfCores": 4, "NumberOfLogicalProcessors": 8,
                 "Manufacturer": "Vendor", "SocketDesignation": "CPU0", "MaxClockSpeed": 3600}],
        "comp_sys": [{"PartOfDomain": True, "Domain": "example.test", "Manufacturer": "Vendor",
                      "Model": "Model", "SystemType": "x64", "SystemFamily": "Family"}],
        "comp_sys_prod": [{"Vendor": "Vendor", "Name": "Product", "UUID": "uuid", "Version": "1"}],
        "graphics": [{"Name": "GPU", "Caption": "GPU", "DriverVersion": "1.2", "DriverDate": "raw date"}],
        "bios": [{"SerialNumber": "ABC", "Manufacturer": "Vendor", "SMBIOSBIOSVersion": "2.0"}],
        "base_board": [{"Manufacturer": "Vendor", "Product": "Board", "SerialNumber": "Mainboard"}],
        "os": [{"Version": "11", "TotalVisibleMemorySize": "8388608", "FreePhysicalMemory": 4194304},
               {"TotalVisibleMemorySize": 10, "FreePhysicalMemory": 11}],
        "mem": [{"Capacity": "8589934592", "Speed": 3200}, {"Capacity": "NaN"}],
        "disk": [{"Model": "NVMe", "Caption": "SSD", "Size": "1099511627776", "InterfaceType": "NVMe", "Status": "OK"}],
        "network_config": [{"Description": "LAN", "IPAddress": ["192.0.2.1", "2001:db8::1"], "DHCPEnabled": True,
                            "IPSubnet": ["255.255.255.0"], "DefaultIPGateway": ["192.0.2.254"]},
                           {"DHCPEnabled": "true", "DNSServerSearchOrder": None}],
        "network_adapter": [{"Name": "LAN", "Speed": "1000000000"}, {"Speed": -1}],
    }
    nested = {key: [[{field: value} for field, value in row.items()] for row in rows] for key, rows in records.items()}
    Agent.objects.filter(pk=51).update(plat="windows", goarch="amd64", wmi_detail=nested,
                                     description="<script>escaped</script>", public_ip="192.0.2.1", time_zone="Europe/Berlin",
                                     logged_in_username="user", last_logged_in_user="previous", maintenance_mode=True,
                                     patches_last_installed=datetime(2024, 1, 2, 3, 4, 5, 123400, tzinfo=timezone.utc))
    records["comp_sys"][0].update(PartOfDomain=False, Workgroup="WORKGROUP")
    Agent.objects.filter(pk=52).update(plat="windows", wmi_detail=records)
    Agent.objects.filter(pk=53).update(plat="linux", wmi_detail=["malformed"])
    Agent.objects.filter(pk=54).update(plat="linux", wmi_detail={
        "cpus": ["CPU"], "gpus": [], "make_model": "Model", "serialnumber": "Serial", "local_ips": ["192.0.2.2"],
        "disks": [{"device": "/dev/sda", "size": "500G", "model": "SSD", "serial": None}],
        "comp_sys": [{"PartOfDomain": "true"}], "mem": [None, "bad", [{"Capacity": True}]],
    })
    Agent.objects.filter(pk=55).update(plat="darwin", wmi_detail={"disks": [], "cpus": [], "local_ips": []})
    Agent.objects.filter(pk=56).update(plat="windows", wmi_detail=None)
    Asset.objects.bulk_create([
        Asset(id=61, site_id=1, agent_id=51, profile_id=51, inventory_number="C51", name="Computer record",
              attributes={"X": "override", "Device": "Computer"}),
        Asset(id=62, site_id=2, agent_id=52, inventory_number="C52", name="WRONG SITE MUST NOT LEAK"),
        Asset(id=63, site_id=1, agent_id=53, profile_id=52, inventory_number="C53", name="WRONG CLIENT MUST NOT LEAK"),
    ])
