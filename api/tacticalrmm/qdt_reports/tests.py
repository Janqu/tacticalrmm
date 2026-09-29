from unittest.mock import patch

from model_bakery import baker

from tacticalrmm.test import TacticalTestCase

from .models import ReportConfiguration, ReportRun


class ReportTests(TacticalTestCase):
    def setUp(self):
        self.authenticate()
        self.setup_coresettings()
        self.site = baker.make("clients.Site")
        self.other_site = baker.make("clients.Site", client=self.site.client)
        self.url = f"/qdt_reports/client/{self.site.client_id}/health/"

    def test_filters_and_site_permissions(self):
        baker.make("agents.Agent", site=self.site, monitoring_type="server")
        baker.make("agents.Agent", site=self.site, monitoring_type="workstation")
        baker.make("agents.Agent", site=self.other_site, monitoring_type="server")
        user = self.create_user_with_roles(["can_view_reports"])
        user.role.can_view_sites.set([self.site])
        self.client.force_authenticate(user=user)
        with patch(
            "qdt_reports.views._agent_check_summary", return_value={"failing": 0}
        ), patch(
            "qdt_reports.views._agent_patch_summary",
            return_value={"pending": 2, "missing": 1, "installed_recently": 3},
        ):
            response = self.client.get(
                self.url, {"monitoring_type": "server", "patch_days": 7}
            )
        self.assertEqual(response.status_code, 200)
        self.assertEqual(response.data["summary"]["total_agents"], 1)
        self.assertEqual(response.data["summary"]["patches_pending"], 2)
        self.assertEqual(response.data["patch_lookback_days"], 7)
        self.assertEqual(response.data["agents"][0]["site_id"], self.site.pk)
        self.assertEqual(
            self.client.get(self.url, {"site_id": self.other_site.pk}).status_code, 404
        )
        options = self.client.get("/qdt_reports/options/").data
        self.assertEqual(
            options["clients"][0]["sites"],
            [{"id": self.site.pk, "name": self.site.name}],
        )
        self.assertFalse(options["can_manage"])

    def test_invalid_filters_and_missing_permissions(self):
        for query in (
            {"patch_days": 0},
            {"patch_days": 366},
            {"patch_days": "bad"},
            {"monitoring_type": "other"},
            {"site_id": -1},
        ):
            self.assertEqual(self.client.get(self.url, query).status_code, 400)
        self.client.force_authenticate(user=self.create_user_with_roles([]))
        self.assertEqual(self.client.get(self.url).status_code, 403)
        self.client.force_authenticate(user=None)
        self.assertEqual(self.client.get(self.url).status_code, 401)

    def test_configurations_are_validated_and_private(self):
        payload = {
            "name": "Patchbericht",
            "configuration": {
                "template": "patches",
                "sections": ["summary", "agents"],
                "client_id": self.site.client_id,
            },
        }
        response = self.client.post(
            "/qdt_reports/configurations/", payload, format="json"
        )
        self.assertEqual(response.status_code, 201)
        url = f'/qdt_reports/configurations/{response.data["id"]}/'
        self.assertEqual(response.data["configuration"]["patch_days"], 30)
        self.client.force_authenticate(user=self.alice)
        self.assertEqual(self.client.get("/qdt_reports/configurations/").data, [])
        self.assertEqual(self.client.delete(url).status_code, 404)
        self.client.force_authenticate(user=self.john)
        payload["configuration"]["sections"] = []
        self.assertEqual(self.client.put(url, payload, format="json").status_code, 400)
        payload["configuration"]["sections"] = ["agents"]
        payload["name"] = "Inventar"
        self.assertEqual(self.client.put(url, payload, format="json").status_code, 200)
        self.assertEqual(ReportConfiguration.objects.get().name, "Inventar")
        viewer = self.create_user_with_roles(["can_view_reports"])
        self.client.force_authenticate(user=viewer)
        self.assertEqual(
            self.client.post(
                "/qdt_reports/configurations/", payload, format="json"
            ).status_code,
            403,
        )
        self.client.force_authenticate(user=self.john)
        self.assertEqual(self.client.delete(url).status_code, 204)

    def test_unrelated_client_denied(self):
        user = self.create_user_with_roles(["can_view_reports"])
        user.role.can_view_sites.set([baker.make("clients.Site")])
        self.client.force_authenticate(user=user)
        self.assertEqual(self.client.get(self.url).status_code, 403)

    def archive(self, **overrides):
        configuration = {
            "client_id": self.site.client_id,
            "template": "health",
            "sections": ["summary", "agents"],
        }
        configuration.update(overrides)
        response = self.client.post(
            "/qdt_reports/runs/",
            {
                "name": "Snapshot",
                "configuration": configuration,
                "snapshot": {"summary": {"total_agents": 999}},
            },
            format="json",
        )
        self.assertEqual(response.status_code, 201)
        return response.data

    def test_archive_is_server_generated_immutable_and_private(self):
        run = self.archive()
        self.assertEqual(run["snapshot"]["summary"]["total_agents"], 0)
        self.assertEqual(len(run["snapshot"]["site_scope"]), 2)
        url = f'/qdt_reports/runs/{run["id"]}/'
        self.assertEqual(
            self.client.patch(url, {"name": "Modified"}, format="json").status_code, 405
        )
        self.site.name = "Renamed"
        self.site.save()
        self.assertNotEqual(
            self.client.get(url).data["snapshot"]["site_scope"][0]["name"], "Renamed"
        )
        listing = self.client.get("/qdt_reports/runs/").data
        self.assertEqual(listing["count"], 1)
        self.assertNotIn("snapshot", listing["results"][0])
        self.client.force_authenticate(user=self.alice)
        self.assertEqual(self.client.get(url).status_code, 404)
        self.assertEqual(self.client.get("/qdt_reports/runs/").data["count"], 0)
        self.client.force_authenticate(user=self.john)
        self.assertEqual(self.client.delete(url).status_code, 204)

    def test_archive_rechecks_revoked_site_permissions(self):
        user = self.create_user_with_roles(["can_manage_reports"])
        user.role.can_view_clients.set([self.site.client])
        self.client.force_authenticate(user=user)
        whole_client = self.archive()
        one_site = self.archive(site_id=self.site.pk)
        user.role.can_view_clients.clear()
        user.role.can_view_sites.set([self.site])
        listing = self.client.get("/qdt_reports/runs/").data
        self.assertEqual([r["id"] for r in listing["results"]], [one_site["id"]])
        self.assertEqual(
            self.client.get(f'/qdt_reports/runs/{whole_client["id"]}/').status_code, 404
        )

    def test_comparison_requires_compatible_ordered_snapshots(self):
        baseline = self.archive()
        current = self.archive()
        run = ReportRun.objects.get(pk=current["id"])
        run.snapshot["summary"]["patches_pending"] = 3
        run.snapshot["agents"] = [{"agent_id": "new-device"}]
        run.save()
        url = f'/qdt_reports/runs/{current["id"]}/compare/'
        result = self.client.get(url, {"baseline_id": baseline["id"]})
        self.assertEqual(result.status_code, 200)
        patch_delta = next(
            m for m in result.data["metrics"] if m["key"] == "patches_pending"
        )
        self.assertEqual(patch_delta["delta"], 3)
        self.assertEqual(result.data["devices_added"], 1)
        self.assertEqual(
            self.client.get(url, {"baseline_id": current["id"]}).status_code, 400
        )
        self.assertEqual(self.client.get(url).status_code, 400)
        different = self.archive(patch_days=7)
        self.assertEqual(
            self.client.get(
                f'/qdt_reports/runs/{different["id"]}/compare/',
                {"baseline_id": baseline["id"]},
            ).status_code,
            400,
        )
        self.client.force_authenticate(user=self.alice)
        self.assertEqual(
            self.client.get(url, {"baseline_id": baseline["id"]}).status_code, 404
        )

    def test_archive_requires_management_permission_and_client(self):
        response = self.client.post(
            "/qdt_reports/runs/",
            {
                "name": "Missing client",
                "configuration": {"template": "health", "sections": ["summary"]},
            },
            format="json",
        )
        self.assertEqual(response.status_code, 400)
        user = self.create_user_with_roles(["can_view_reports"])
        self.client.force_authenticate(user=user)
        self.assertEqual(
            self.client.post("/qdt_reports/runs/", {}, format="json").status_code, 403
        )


class DeliveryTests(TacticalTestCase):
    def setUp(self):
        self.authenticate()
        self.setup_coresettings()
        self.site = baker.make("clients.Site")
        self.payload = {
            "name": "Wochenbericht", "recipients": ["reports@example.com"],
            "frequency": "weekly", "run_time": "08:00", "timezone": "Europe/Berlin",
            "weekday": 0, "month_day": 1,
            "configuration": {
                "client_id": self.site.client_id, "template": "health",
                "sections": ["summary", "agents", "alerts"],
            },
        }

    def create_delivery(self):
        from .models import ReportDelivery
        response = self.client.post("/qdt_reports/deliveries/", self.payload, format="json")
        self.assertEqual(response.status_code, 201, response.data)
        return ReportDelivery.objects.get(pk=response.data["id"])

    def test_validation_ownership_and_permissions(self):
        from copy import deepcopy
        for values in [
            {"recipients": []}, {"recipients": ["invalid"]},
            {"timezone": "../etc/passwd"}, {"weekday": 7}, {"month_day": 0},
            {"run_time": "08:00:30"}, {"frequency": "hourly"}, {"name": "Invalid\nSubject"},
            {"configuration": {"template": "health", "sections": ["summary"]}},
        ]:
            data = deepcopy(self.payload)
            data.update(values)
            self.assertEqual(self.client.post("/qdt_reports/deliveries/", data, format="json").status_code, 400)
        delivery = self.create_delivery()
        url = f"/qdt_reports/deliveries/{delivery.pk}/"
        self.client.force_authenticate(user=self.alice)
        self.assertEqual(self.client.get("/qdt_reports/deliveries/").data, [])
        self.assertEqual(self.client.delete(url).status_code, 404)
        self.client.force_authenticate(user=self.create_user_with_roles(["can_view_reports"]))
        self.assertEqual(self.client.post("/qdt_reports/deliveries/", self.payload, format="json").status_code, 403)
        self.client.force_authenticate(user=self.john)
        self.assertEqual(self.client.patch(url, {"enabled": False}, format="json").status_code, 200)
        self.assertEqual(self.client.delete(url).status_code, 204)

    def test_calendar_dst_weekly_and_month_end(self):
        from datetime import datetime, time, timezone
        from .delivery import next_occurrence
        values = dict(frequency="daily", run_time=time(2, 30), timezone="Europe/Berlin",
                      weekday=0, month_day=31)
        utc = timezone.utc
        self.assertEqual(next_occurrence(values, datetime(2026, 3, 28, 3, tzinfo=utc)),
                         datetime(2026, 3, 30, 0, 30, tzinfo=utc))
        self.assertEqual(next_occurrence(values, datetime(2026, 10, 25, 0, 30, tzinfo=utc)),
                         datetime(2026, 10, 26, 1, 30, tzinfo=utc))
        values["frequency"] = "monthly"
        self.assertEqual(next_occurrence(values, datetime(2026, 4, 1, tzinfo=utc)),
                         datetime(2026, 5, 31, 0, 30, tzinfo=utc))
        values["frequency"] = "weekly"
        self.assertEqual(next_occurrence(values, datetime(2026, 9, 11, tzinfo=utc)),
                         datetime(2026, 9, 14, 0, 30, tzinfo=utc))

    def make_due(self, delivery):
        from django.utils import timezone
        delivery.next_run_at = timezone.now() - timezone.timedelta(days=10)
        delivery.save(update_fields=["next_run_at"])

    @patch("core.models.CoreSettings.send_mail", return_value=("ok", True))
    def test_send_once_escape_content_and_failure(self, send):
        from .tasks import send_due_reports
        self.site.client.name = "<script>alert(1)</script>"
        self.site.client.save()
        delivery = self.create_delivery()
        self.make_due(delivery)
        send_due_reports()
        send_due_reports()
        self.assertEqual(send.call_count, 1)
        kwargs = send.call_args.kwargs
        self.assertEqual(kwargs["override_recipients"], ["reports@example.com"])
        self.assertIn("&lt;script&gt;", kwargs["attachment"])
        self.assertNotIn("<script>", kwargs["attachment"])
        delivery.refresh_from_db()
        self.assertEqual(delivery.last_status, "sent")
        self.assertIsNotNone(delivery.last_sent_at)
        self.make_due(delivery)
        send.return_value = ("SMTP password must not be exposed", False)
        send_due_reports()
        delivery.refresh_from_db()
        self.assertEqual(delivery.last_status, "failed")
        self.assertNotIn("password", delivery.last_error)
        send_due_reports()
        self.assertEqual(send.call_count, 2)

    @patch("qdt_reports.tasks.send_message")
    @patch("qdt_reports.tasks.channel_token", return_value="secret")
    @patch("core.models.CoreSettings.send_mail", return_value=("ok", True))
    def test_matrix_channels_notified_best_effort(self, send_mail, channel_token, send_message):
        from alerts.models import MatrixChannel
        from .tasks import send_due_reports
        channel = baker.make(MatrixChannel, enabled=True)
        delivery = self.create_delivery()
        delivery.matrix_channels.add(channel)

        self.make_due(delivery)
        send_due_reports()
        self.assertEqual(send_message.call_count, 1)
        self.assertIn("versendet", send_message.call_args.args[3])

        send_mail.return_value = ("boom", False)
        self.make_due(delivery)
        send_due_reports()
        self.assertEqual(send_message.call_count, 2)
        self.assertIn("konnte nicht", send_message.call_args.args[3])

        channel.enabled = False
        channel.save()
        self.make_due(delivery)
        send_due_reports()
        self.assertEqual(send_message.call_count, 2)

    @patch("core.models.CoreSettings.send_mail", return_value=("ok", True))
    def test_revoked_scope_inactive_owner_and_paused_plan_never_send(self, send):
        from .tasks import send_due_reports
        user = self.create_user_with_roles(["can_manage_reports"])
        other_site = baker.make("clients.Site", client=self.site.client)
        user.role.can_view_clients.set([self.site.client])
        self.client.force_authenticate(user=user)
        delivery = self.create_delivery()
        user.role.can_view_clients.clear()
        user.role.can_view_sites.set([other_site])
        self.make_due(delivery)
        send_due_reports()
        delivery.refresh_from_db()
        self.assertEqual(delivery.last_status, "blocked")
        send.assert_not_called()
        user.role.can_view_clients.set([self.site.client])
        user.is_active = False
        user.save()
        self.make_due(delivery)
        send_due_reports()
        send.assert_not_called()
        user.is_active = True
        user.save()
        user.role.can_manage_reports = False
        user.role.save()
        self.make_due(delivery)
        send_due_reports()
        send.assert_not_called()
        delivery.enabled = False
        delivery.save()
        self.make_due(delivery)
        send_due_reports()
        send.assert_not_called()


class PrinterReportTests(TacticalTestCase):
    def test_supply_history_rate_and_staleness(self):
        from django.utils import timezone
        from .printers import build_printer_report
        from qdt_snmp.models import SnmpReading
        from clients.models import Site
        now = timezone.now()
        for metric, values in [("supply.black", [80, 60, None, 90, 95]), ("pages.total", [100, 200, 300, 400, 500])]:
            for index, value in enumerate(values):
                reading = SnmpReading.objects.create(device=self.device, metric=metric, value=value)
                SnmpReading.objects.filter(pk=reading.pk).update(timestamp=now - timezone.timedelta(days=5-index))
        report = build_printer_report(self.site.client, Site.objects.filter(pk=self.site.pk), {"patch_days": 30}, now, now-timezone.timedelta(days=30))
        rows = {(r[3], r[4]): r[5] for r in report["topic"]["rows"]}
        self.assertEqual(rows["Füllstandsverlauf", "supply.black: gültige / ungültige Messungen"], "4 / 1")
        self.assertEqual(rows["Füllstandsverlauf", "supply.black: Minimum / Maximum"], "60 % / 95 %")
        self.assertEqual(rows["Füllstandsverlauf", "supply.black: Nettoänderung (Prozentpunkte)"], "15.0")
        self.assertEqual(rows["Füllstandsverlauf", "supply.black: beobachtete Anstiege"], "1")
        self.assertEqual(rows["Druckleistung", "pages.total: Zählereinheiten je gemessenem Tag"], "100.0")
        self.assertEqual(report["summary"]["printers_stale_readings"], 1)

    def setUp(self):
        from django.utils import timezone
        self.authenticate()
        self.setup_coresettings()
        self.site = baker.make("clients.Site")
        self.device = baker.make("qdt_snmp.SnmpDevice", site=self.site, name="Printer <A>",
                                 device_type="printer", ip="192.0.2.30", community="do-not-export",
                                 model_name="Laser", serial="PRINT-123", last_seen=timezone.now())
        self.url = f"/qdt_reports/client/{self.site.client_id}/health/"

    def reading(self, metric, value, days=0):
        from django.utils import timezone
        from qdt_snmp.models import SnmpReading
        sample = SnmpReading.objects.create(device=self.device, metric=metric, value=value)
        SnmpReading.objects.filter(pk=sample.pk).update(timestamp=timezone.now() - timezone.timedelta(days=days))

    def report(self, **options):
        response = self.client.get(self.url, {"template": "printers", **options})
        self.assertEqual(response.status_code, 200, response.data)
        return response.data

    def test_supplies_wear_consumption_archive_email_and_comparison(self):
        from .models import ReportRun
        from .tasks import render_report
        self.reading("pages.total", 500, 31)
        self.reading("pages.total", 1000, 29)
        self.reading("pages.total", 1600)
        self.reading("pages.color", 200, 29)
        self.reading("pages.color", 300)
        self.reading("supply.black", 8)
        self.reading("supply.drum", 15)
        report = self.report()
        self.assertEqual(report["summary"]["printed_pages_measured"], 600)
        self.assertEqual(report["summary"]["printers_with_volume"], 1)
        self.assertEqual(report["summary"]["printers_attention"], 1)
        self.assertIn("15 %", str(report["topic"]["rows"]))
        self.assertNotIn("do-not-export", str(report))
        self.assertEqual(report["agents"], [])
        config = {"template": "printers", "client_id": self.site.client_id,
                  "patch_days": 30, "sections": ["summary", "agents", "recommendations", "alerts"]}
        html = render_report("Printers", config, report)
        self.assertIn("Printer &lt;A&gt;", html)
        self.assertIn("600 (Zählerdifferenz)", html)
        baseline = self.client.post("/qdt_reports/runs/", {"name": "Printers", "configuration": config}, format="json")
        self.assertEqual(baseline.status_code, 201, baseline.data)
        run = ReportRun.objects.get(pk=baseline.data["id"])
        self.assertEqual(run.snapshot["summary"]["printed_pages_measured"], 600)
        self.assertEqual(run.snapshot["devices"][0]["device_id"], self.device.pk)
        baker.make("qdt_snmp.SnmpDevice", site=self.site, device_type="printer")
        current = self.client.post("/qdt_reports/runs/", {"name": "Printers", "configuration": config}, format="json")
        comparison = self.client.get(f'/qdt_reports/runs/{current.data["id"]}/compare/', {"baseline_id": run.pk})
        self.assertEqual(comparison.status_code, 200, comparison.data)
        self.assertEqual(comparison.data["devices_added"], 1)
        delivery = self.client.post("/qdt_reports/deliveries/", {
            "name": "Printers", "configuration": config, "recipients": ["reports@example.com"],
            "frequency": "daily", "run_time": "08:00",
        }, format="json")
        self.assertEqual(delivery.status_code, 201, delivery.data)

    def test_resets_missing_values_and_partial_coverage(self):
        from qdt_snmp.models import SnmpReading
        for values, measured, expected in [
            ([1000, 100, 1600], 0, "Zählerrücksetzung"),
            ([1000, None, 1600], 0, "ungültige"),
            ([1000], 0, "mindestens zwei"),
            ([1000, 1000], 1, "0 (Zählerdifferenz)"),
            ([-2, 1000], 0, "ungültige"),
        ]:
            with self.subTest(values=values):
                SnmpReading.objects.filter(device=self.device).delete()
                for index, value in enumerate(values):
                    self.reading("pages.total", value, 3 - index)
                report = self.report()
                self.assertEqual(report["summary"]["printers_with_volume"], measured)
                self.assertIn(expected, str(report["topic"]["rows"]))
        self.reading("supply.black", 50, 1)
        self.reading("supply.black", None)
        self.reading("supply.drum", -3)
        self.reading("supply.fuser", 101)
        rows = self.report()["topic"]["rows"]
        for metric in ("supply.black", "supply.drum", "supply.fuser"):
            self.assertEqual(next(r[5] for r in rows if r[4] == metric), "Unbekannt")
        self.assertEqual(self.report(patch_days=1)["summary"]["printers_without_volume"], 1)

    def test_printer_scope_and_missing_telemetry(self):
        other = baker.make("clients.Site", client=self.site.client)
        hidden = baker.make("qdt_snmp.SnmpDevice", site=other, name="Hidden printer", device_type="printer")
        baker.make("qdt_snmp.SnmpReading", device=hidden, metric="supply.secret", value=99)
        baker.make("qdt_snmp.SnmpDevice", site=self.site, name="Switch", device_type="switch")
        user = self.create_user_with_roles(["can_view_reports"])
        user.role.can_view_sites.set([self.site])
        self.client.force_authenticate(user=user)
        report = self.report(monitoring_type="server")
        self.assertEqual(report["summary"]["total_printers"], 1)
        self.assertEqual(report["summary"]["printers_without_readings"], 1)
        self.assertEqual(report["summary"]["printers_without_volume"], 1)
        self.assertNotIn("Hidden printer", str(report))
        self.assertNotIn("supply.secret", str(report))
        self.assertNotIn("Switch", str(report))
        self.assertEqual(self.client.get(self.url, {"template": "printers", "site_id": other.pk}).status_code, 404)


class TopicTests(TacticalTestCase):
    def test_inventory_component_details_and_capacity_actions(self):
        self.agent.wmi_detail = {
            "mem": [[{"DeviceLocator": "DIMM A1", "Capacity": 4 * 1024 ** 3, "ConfiguredClockSpeed": 3200}]],
            "os": [[{"BuildNumber": "12345", "TotalVisibleMemorySize": 4 * 1024 ** 2, "FreePhysicalMemory": 1024 ** 2}]],
            "bios": [[{"SMBIOSBIOSVersion": "1.2.3"}]],
            "network_adapter": [[{"Name": "LAN", "Speed": 1000000000}]],
        }
        self.agent.save()
        topic = self.report("inventory")["topic"]
        rows = {(r[2], r[3]): r[4] for r in topic["rows"] if r[0] == "Small"}
        self.assertEqual(rows["RAM-Modul 1", "Kapazität (GiB)"], "4.0")
        self.assertEqual(rows["RAM-Modul 1", "Steckplatz"], "DIMM A1")
        self.assertEqual(rows["Betriebssystemdetails 1", "RAM belegt beim Inventarscan (%)"], "75.0")
        self.assertEqual(rows["BIOS 1", "Version"], "1.2.3")
        self.assertEqual(rows["Netzwerkhardware 1", "Gemeldete Geschwindigkeit (Mbit/s)"], "1000.0")
        self.assertEqual(len(topic["actions"]), 2)
        self.assertEqual(self.report("inventory", ram_below_gb=4, disk_free_below_percent=5)["topic"]["actions"], [])

    def setUp(self):
        self.authenticate()
        self.setup_coresettings()
        self.site = baker.make("clients.Site")
        self.agent = baker.make(
            "agents.Agent", site=self.site, hostname="Small", total_ram=4,
            monitoring_type="workstation", needs_reboot=True,
            disks=[{"device": "C:", "percent": 95, "free": "5G", "total": "100G"}],
        )
        self.other = baker.make(
            "agents.Agent", site=self.site, hostname="Large", total_ram=8,
            monitoring_type="server", needs_reboot=False,
            disks={"C": {"device": "C:", "percent": 90, "free": "10G", "total": "100G"}},
        )
        self.url = f"/qdt_reports/client/{self.site.client_id}/health/"

    def report(self, template, **options):
        response = self.client.get(self.url, {"template": template, **options})
        self.assertEqual(response.status_code, 200, response.data)
        return response.data

    def test_inventory_groups_keep_same_named_devices_separate(self):
        from .tasks import render_report
        from agents.models import Agent
        Agent.objects.filter(site=self.site).update(hostname="Shared name")
        report = self.report("inventory")
        topic = report["topic"]
        groups = topic["device_groups"]
        self.assertEqual(len(groups), 2)
        self.assertEqual(len({group["agent_id"] for group in groups}), 2)
        restored = []
        for group in groups:
            self.assertGreater(group["row_count"], 0)
            restored.extend(topic["rows"][group["row_start"]:group["row_start"] + group["row_count"]])
        self.assertEqual(restored, topic["rows"])
        html = render_report("Inventory", {"template": "inventory", "patch_days": 30, "sections": ["agents"]}, report)
        self.assertEqual(html.count('<article class="inventory-device">'), 2)
        self.assertEqual(html.count("<h3>Shared name</h3>"), 2)
        self.assertIn("break-before:page", html)
        del topic["device_groups"]  # Archived snapshots without groups remain readable.
        self.assertIn("Shared name", render_report("Old report", {"template": "inventory", "patch_days": 30, "sections": ["agents"]}, report))

    def test_full_inventory_hardware_network_and_permissions(self):
        from .tasks import render_report
        self.agent.wmi_detail = {
            "comp_sys": [[{"PartOfDomain": True}, {"Domain": "example.local"}, {"Model": "OptiPlex"}]],
            "comp_sys_prod": [[{"Vendor": "Dell"}]],
            "cpu": [[{"Name": "Example CPU", "NumberOfCores": 4, "NumberOfLogicalProcessors": 8}]],
            "bios": [[{"SerialNumber": "SN-123"}]],
            "disk": [[{"Caption": "Example SSD", "InterfaceType": "SCSI", "Size": str(512 * 1024 ** 3)}]],
            "network_config": [[{"Description": "Ethernet", "IPAddress": ["192.0.2.10", "2001:db8::10"],
                                  "MACAddress": "AA:BB:CC:DD:EE:FF", "DefaultIPGateway": ["192.0.2.1"],
                                  "DNSServerSearchOrder": ["192.0.2.2"], "DHCPEnabled": False}]],
            "secret": "not-exported",
        }
        self.agent.public_ip = "198.51.100.10"
        self.agent.description = "<script>inventory</script>"
        self.agent.disks.append({"device": "D:", "percent": 100, "total": "200G", "free": "0G"})
        self.agent.save()
        report = self.report("inventory")
        values = {(r[2], r[3]): r[4] for r in report["topic"]["rows"] if r[0] == "Small"}
        for key, expected in {
            ("Netzwerk", "Domänenmitglied"): "Ja", ("Netzwerk", "Domäne"): "example.local",
            ("Netzwerk", "Öffentliche IP"): "198.51.100.10",
            ("Netzwerkadapter 1", "IP-Adressen"): "192.0.2.10; 2001:db8::10",
            ("Netzwerkadapter 1", "DHCP"): "Nein", ("Hardware", "Hersteller / Modell"): "Dell OptiPlex",
            ("Hardware", "Seriennummer"): "SN-123", ("Hardware", "CPU"): "Example CPU, 4C/8T",
            ("Hardware", "Installierter RAM (GB)"): "4.0",
            ("Hardware", "Physischer Datenträger 1"): "Example SSD 512GB SCSI",
            ("Laufwerk 1", "Gesamtgröße"): "100G", ("Laufwerk 1", "Freier Speicher"): "5G",
            ("Laufwerk 2", "Frei (%)"): "0.0",
        }.items():
            self.assertEqual(values[key], expected, key)
        self.assertEqual(report["summary"]["domain_joined"], 1)
        self.assertNotIn("not-exported", str(report))
        html = render_report("Inventory", {"template": "inventory", "patch_days": 30,
                             "sections": ["summary", "agents"]}, report)
        self.assertIn("&lt;script&gt;inventory&lt;/script&gt;", html)
        self.assertIn("Example SSD 512GB SCSI", html)
        forbidden_site = baker.make("clients.Site", client=self.site.client)
        baker.make("agents.Agent", site=forbidden_site, hostname="Forbidden")
        user = self.create_user_with_roles(["can_view_reports"])
        user.role.can_view_sites.set([self.site])
        self.client.force_authenticate(user=user)
        self.assertNotIn("Forbidden", str(self.report("inventory")))
        self.assertEqual({r[0] for r in self.report("inventory", monitoring_type="server")["topic"]["rows"]}, {"Large"})

    def test_inventory_unknown_workgroup_and_posix(self):
        cases = [
            ("windows", {"comp_sys": [[{"PartOfDomain": False, "Domain": "WORKGROUP"}]]}, "Nein", "WORKGROUP"),
            ("windows", {"comp_sys": [{"PartOfDomain": True, "Domain": "example.local"}]}, "Ja", "Unbekannt"),
            ("windows", {"comp_sys": [[{"PartOfDomain": "false"}]]}, "Unbekannt", "Unbekannt"),
            ("windows", {"comp_sys": [None], "network_config": [None, 3]}, "Unbekannt", "Unbekannt"),
            ("windows", None, "Unbekannt", "Unbekannt"),
            ("linux", {"local_ips": ["2001:db8::20"], "cpus": ["ARM CPU"], "disks": []}, "Unbekannt", "Unbekannt"),
            ("darwin", {}, "Unbekannt", "Unbekannt"),
        ]
        for platform, wmi, joined, workgroup in cases:
            with self.subTest(platform=platform, wmi=wmi):
                self.agent.plat = platform
                self.agent.wmi_detail = wmi
                self.agent.total_ram = None
                self.agent.disks = [None, {"percent": "NaN"}, {"percent": 101}]
                self.agent.save()
                rows = self.report("inventory")["topic"]["rows"]
                values = {(r[2], r[3]): r[4] for r in rows if r[0] == "Small"}
                self.assertEqual(values["Netzwerk", "Domänenmitglied"], joined)
                self.assertEqual(values["Netzwerk", "Arbeitsgruppe"], workgroup)
                self.assertEqual(values["Hardware", "Installierter RAM (GB)"], "Unbekannt")
                for index in (1, 2, 3):
                    self.assertEqual(values[f"Laufwerk {index}", "Frei (%)"], "Unbekannt")
                if platform == "linux":
                    self.assertEqual(values["Netzwerk", "Lokale IP-Adressen"], "2001:db8::20")
                    self.assertEqual(values["Hardware", "CPU"], "ARM CPU")

    def test_resource_boundaries_and_missing_data(self):
        missing = baker.make("agents.Agent", site=self.site, total_ram=None,
                             disks=[{"percent": "NaN"}, None])
        ram = self.report("low_ram")
        self.assertEqual([r[0] for r in ram["topic"]["rows"]], ["Small"])
        self.assertEqual(ram["summary"]["inventory_unknown"], 1)
        self.assertEqual(self.report("low_ram", ram_below_gb=9)["summary"]["low_ram"], 2)
        disk = self.report("low_disk")
        self.assertEqual(disk["topic"]["rows"][0][2:4], ["C:", 5])
        self.assertEqual(disk["summary"]["low_disk_volumes"], 1)
        self.assertEqual(disk["summary"]["inventory_unknown"], 1)
        self.assertEqual(self.report("low_disk", disk_free_below_percent=11)["summary"]["low_disk_devices"], 2)
        missing.disks = [{"device": "Z:", "percent": 100}]
        missing.save()
        self.assertEqual(self.report("low_disk")["topic"]["rows"][0][3], 0)
        for params in [
            {"ram_below_gb": 0}, {"ram_below_gb": 4097},
            {"disk_free_below_percent": 101}, {"disk_free_below_percent": -1},
            {"template": "unsupported"}, {"software_query": "x" * 121},
        ]:
            self.assertEqual(self.client.get(self.url, params).status_code, 400)

    def test_software_filter_allowlist_and_scope(self):
        baker.make("software.InstalledSoftware", agent=self.agent, software=[
            {"name": "<script>Office</script>", "version": "2024", "publisher": "Example",
             "install_date": "2026-01-01", "uninstall_string": "secret-command"},
            {"name": "Browser", "version": "1"},
        ])
        forbidden_site = baker.make("clients.Site", client=self.site.client)
        forbidden_agent = baker.make("agents.Agent", site=forbidden_site)
        baker.make("software.InstalledSoftware", agent=forbidden_agent,
                   software=[{"name": "Hidden software"}])
        user = self.create_user_with_roles(["can_manage_reports"])
        user.role.can_view_sites.set([self.site])
        self.client.force_authenticate(user=user)
        report = self.report("software", software_query="OFFICE")
        self.assertEqual(report["summary"]["software_installations"], 1)
        self.assertEqual(report["summary"]["inventory_unknown"], 1)
        row = report["topic"]["rows"][0]
        self.assertEqual(row, ["Small", self.site.name, "<script>Office</script>",
                               "2024", "Example", "2026-01-01"])
        self.assertNotIn("secret-command", str(report))
        self.assertNotIn("Hidden software", str(self.report("software")))
        self.assertEqual(self.report("software", monitoring_type="server")["topic"]["rows"], [])

    def test_topics_survive_archive_compare_and_email(self):
        from .tasks import render_report
        from .models import ReportRun
        for template in ("inventory", "low_ram", "low_disk", "software", "reboots", "offline"):
            config = {
                "template": template, "client_id": self.site.client_id,
                "sections": ["summary", "agents"], "ram_below_gb": 16,
                "disk_free_below_percent": 20, "software_query": "",
            }
            response = self.client.post("/qdt_reports/runs/",
                {"name": template, "configuration": config}, format="json")
            self.assertEqual(response.status_code, 201, response.data)
            run = ReportRun.objects.get(pk=response.data["id"])
            self.assertEqual(run.snapshot["topic"], self.report(
                template, ram_below_gb=16, disk_free_below_percent=20)["topic"])
            html = render_report("<Title>", run.configuration, self.report(
                template, ram_below_gb=16, disk_free_below_percent=20))
            self.assertIn("&lt;Title&gt;", html)
            self.assertIn(run.snapshot["topic"]["table_title"], html)
            self.assertNotIn("Patchinstallationen: letzte", html)
            delivery = self.client.post("/qdt_reports/deliveries/", {
                "name": template, "configuration": config,
                "recipients": ["report@example.com"], "frequency": "daily",
                "run_time": "08:00",
            }, format="json")
            self.assertEqual(delivery.status_code, 201, delivery.data)
        baseline = self.client.post("/qdt_reports/runs/", {
            "name": "RAM", "configuration": {**config, "template": "low_ram"},
        }, format="json").data
        current = self.client.post("/qdt_reports/runs/", {
            "name": "RAM", "configuration": {**config, "template": "low_ram", "ram_below_gb": 8},
        }, format="json").data
        comparison = self.client.get(f'/qdt_reports/runs/{current["id"]}/compare/',
                                     {"baseline_id": baseline["id"]})
        self.assertEqual(comparison.status_code, 400)

    def test_software_truncation_is_explicit_and_email_escapes(self):
        from .tasks import render_report
        baker.make("software.InstalledSoftware", agent=self.agent,
                   software=[{"name": "<img src=x>", "publisher": "<script>"}] * 3)
        with patch("qdt_reports.topics.MAX_SOFTWARE_ROWS", 2):
            report = self.report("software")
        self.assertEqual(report["summary"]["software_installations"], 3)
        self.assertEqual(len(report["topic"]["rows"]), 2)
        self.assertTrue(any("2 von 3" in n for n in report["topic"]["notes"]))
        html = render_report("Software", {"template": "software", "patch_days": 30,
                              "sections": ["summary", "agents"]}, report)
        self.assertIn("&lt;img src=x&gt;", html)
        self.assertNotIn("<img src=x>", html)
