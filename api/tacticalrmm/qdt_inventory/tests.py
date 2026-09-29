from unittest.mock import patch
from model_bakery import baker
from tacticalrmm.test import TacticalTestCase

from .models import Asset, AssetEvent, DeviceProfile


class InventoryTests(TacticalTestCase):
    def test_device_record_directly_from_installed_agent(self):
        url = f"{self.base}from-agent/{self.agent.agent_id}/"
        self.assertEqual(self.client.get(url).status_code, 404)
        self.assertEqual(Asset.objects.count(), 0)
        created = self.client.post(url, {}, format="json")
        self.assertEqual(created.status_code, 201, created.data)
        self.assertEqual(created.data["name"], self.agent.hostname)
        self.assertEqual(created.data["agent"], self.agent.agent_id)
        repeated = self.client.post(url, {}, format="json")
        self.assertEqual(repeated.status_code, 200)
        self.assertEqual(repeated.data["id"], created.data["id"])
        self.assertEqual(Asset.objects.count(), 1)
        self.assertEqual(AssetEvent.objects.count(), 1)
        readonly = self.create_user_with_roles(["can_list_sites"])
        readonly.role.can_view_sites.set([self.site])
        self.client.force_authenticate(user=readonly)
        self.assertEqual(self.client.get(url).status_code, 200)
        self.assertEqual(self.client.post(url, {}, format="json").status_code, 403)
        readonly.role.can_view_sites.set([self.other])
        self.assertEqual(self.client.get(url).status_code, 404)

    def test_detailed_agent_inventory_reuses_report_and_preserves_missing_values(self):
        self.agent.wmi_detail = {
            "cpu": [[{"Name": "Example CPU"}, {"NumberOfCores": 8}, {"NumberOfLogicalProcessors": 16}]],
            "comp_sys": [{"PartOfDomain": False, "Domain": "WORKGROUP"}],
            "network_config": [{"IPAddress": ["192.0.2.5", "2001:db8::5"], "DHCPEnabled": False}],
            "mem": [{"Capacity": 17179869184, "DeviceLocator": "DIMM1"}],
            "secret": "must-not-export",
        }
        self.agent.save(update_fields=["wmi_detail"])
        asset = self.create(agent=self.agent.agent_id)
        detected = asset["detected"]
        self.assertEqual(detected["Prozessor 1 · Kerne"], "8")
        self.assertEqual(detected["Prozessor 1 · Logische Prozessoren"], "16")
        self.assertEqual(detected["Netzwerk · Domänenmitglied"], "Nein")
        self.assertEqual(detected["Netzwerkadapter 1 · DHCP"], "Nein")
        self.assertEqual(detected["Netzwerkadapter 1 · IP-Adressen"], "192.0.2.5; 2001:db8::5")
        self.assertEqual(detected["RAM-Modul 1 · Kapazität (GiB)"], "16.0")
        self.assertEqual(detected["Prozessor 1 · Sockel"], "Unbekannt")
        self.assertNotIn("must-not-export", str(detected))
        listed = self.client.get(self.base + "assets/").data["results"][0]["detected"]
        self.assertNotIn("Prozessor 1 · Kerne", listed)
        loaded = self.client.get(f'{self.base}assets/{asset["id"]}/').data
        self.assertEqual(loaded["detected"], detected)

    def test_switch_list_omits_port_payload_and_details_keep_exact_values(self):
        from django.db import connection
        from django.test.utils import CaptureQueriesContext
        device = baker.make("qdt_snmp.SnmpDevice", site=self.site, device_type="switch", switch_snapshot={
            "collected_at": "2026-09-19T12:00:00Z", "incomplete": False,
            "ports": [{"index": i, "name": f"Port {i}", "oper_status": 1, "admin_status": 2,
                       "in_octets": "18446744073709551615"} for i in range(1, 257)],
            "poe_ports": [{"group": 1, "port": 7, "status": 3}], "poe_power": []})
        asset = self.create(snmp_device=device.pk)
        detected = asset["detected"]
        self.assertEqual(detected["Interface 1 · Linkstatus"], "Verbunden")
        self.assertEqual(detected["Interface 1 · Administration"], "Deaktiviert")
        self.assertEqual(detected["Interface 256 · Empfangen (Bytes, Zähler)"], "18446744073709551615")
        self.assertEqual(detected["PoE 1/7 · Versorgung"], "Versorgt")
        with CaptureQueriesContext(connection) as queries:
            response = self.client.get(self.base + "assets/")
        self.assertEqual(response.status_code, 200)
        listed = next(row for row in response.data["results"] if row["id"] == asset["id"])
        self.assertFalse(any(key.startswith("Interface ") for key in listed["detected"]))
        self.assertFalse(any('"switch_snapshot"' in query["sql"] for query in queries))
        self.assertEqual(self.client.get(f'{self.base}assets/{asset["id"]}/').data["detected"], detected)

    def test_attachments_encryption_permissions_limits_and_tampering(self):
        import tempfile
        from pathlib import Path
        from cryptography.fernet import Fernet
        from django.test import override_settings
        from django.core.files.uploadedfile import SimpleUploadedFile
        from .models import AssetAttachment
        asset = self.create(agent=self.agent.agent_id)
        url = f'{self.base}assets/{asset["id"]}/attachments/'
        content = b"confidential-document-content"
        with tempfile.TemporaryDirectory() as directory:
            key = Path(directory) / "key"
            key.write_bytes(Fernet.generate_key())
            with override_settings(QDT_INVENTORY_ATTACHMENT_KEY_FILE=str(key)):
                result = self.client.post(url, {"file": SimpleUploadedFile("private.pdf", content)}, format="multipart")
                self.assertEqual(result.status_code, 201, result.data)
                attachment = AssetAttachment.objects.get()
                self.assertNotIn(content, bytes(attachment.encrypted_content))
                self.assertNotIn(b"private.pdf", bytes(attachment.encrypted_name))
                self.assertEqual(self.client.get(url).data[0]["name"], "private.pdf")
                download_url = f'{url}{attachment.pk}/'
                response = self.client.get(download_url)
                self.assertEqual(b"".join(response.streaming_content), content)
                self.assertEqual(response["Cache-Control"], "no-store")
                self.assertIn("attachment;", response["Content-Disposition"])
                for name, payload in [("bad.svg", b"<svg/>"), ("empty.pdf", b""), ("large.pdf", b"x" * (10 * 1024 * 1024 + 1))]:
                    response = self.client.post(url, {"file": SimpleUploadedFile(name, payload)}, format="multipart")
                    self.assertEqual(response.status_code, 400)
                readonly = self.create_user_with_roles(["can_list_sites"])
                readonly.role.can_view_sites.set([self.site])
                self.client.force_authenticate(user=readonly)
                self.assertEqual(self.client.get(download_url).status_code, 200)
                self.assertEqual(self.client.delete(download_url).status_code, 403)
                self.assertEqual(self.client.post(url, {}, format="multipart").status_code, 403)
                readonly.role.can_view_sites.set([self.other])
                self.assertEqual(self.client.get(download_url).status_code, 404)
                self.client.force_authenticate(user=self.john)
                key.write_bytes(Fernet.generate_key())
                self.assertEqual(self.client.get(download_url).status_code, 503)
                key.unlink()
                self.assertEqual(self.client.post(url, {"file": SimpleUploadedFile("new.pdf", content)}, format="multipart").status_code, 503)
                self.assertEqual(self.client.delete(download_url).status_code, 204)
                self.assertFalse(AssetAttachment.objects.exists())

    def test_import_is_explicit_idempotent_and_scoped(self):
        first = self.client.post(self.base + "import/", {"site": self.site.pk}, format="json")
        self.assertEqual(first.status_code, 200, first.data)
        self.assertEqual(first.data["created"], 2)
        self.assertEqual(first.data["conflicts"], [])
        self.assertEqual(AssetEvent.objects.count(), 2)
        second = self.client.post(self.base + "import/", {"site": self.site.pk}, format="json")
        self.assertEqual(second.data["created"], 0)
        self.assertEqual(second.data["already_linked"], 2)
        self.assertEqual(Asset.objects.count(), 2)
        self.assertEqual(self.client.post(self.base + "import/", {"site": "bad"}, format="json").status_code, 400)
        user = self.create_user_with_roles(["can_manage_sites"])
        user.role.can_view_sites.set([self.site])
        self.client.force_authenticate(user=user)
        self.assertEqual(self.client.post(self.base + "import/", {"site": self.other.pk}, format="json").status_code, 404)

    def test_linked_records_appear_in_reports_and_profile_updates_require_full_scope(self):
        self.create(agent=self.agent.agent_id, assigned_to="Alice", attributes={"Supportvertrag": "Gold"})
        self.create(inventory_number="SNMP-001", snmp_device=self.printer.pk, assigned_to="Bob")
        for template, expected in [("inventory", "Alice"), ("printers", "Bob")]:
            report = self.client.get(f"/qdt_reports/client/{self.site.client_id}/health/", {"template": template})
            self.assertEqual(report.status_code, 200, report.data)
            self.assertIn(expected, str(report.data["topic"]["rows"]))
        sibling = baker.make("clients.Site", client=self.site.client)
        user = self.create_user_with_roles(["can_manage_sites"])
        user.role.can_view_sites.set([self.site])
        self.client.force_authenticate(user=user)
        response = self.client.post(self.base + "profiles/", {"client": self.site.client_id, "name": "Shared"}, format="json")
        self.assertEqual(response.status_code, 400)
        user.role.can_view_sites.add(sibling)
        self.assertEqual(self.client.post(self.base + "profiles/", {"client": self.site.client_id, "name": "Shared"}, format="json").status_code, 201)

    def setUp(self):
        self.authenticate()
        self.setup_coresettings()
        self.site = baker.make("clients.Site")
        self.other = baker.make("clients.Site")
        self.agent = baker.make("agents.Agent", site=self.site, hostname="PC-01")
        self.printer = baker.make("qdt_snmp.SnmpDevice", site=self.site, name="Printer", community="secret")
        self.base = "/qdt_inventory/"

    def create(self, **values):
        response = self.client.post(self.base + "assets/", {
            "site": self.site.pk, "name": "Workstation", "inventory_number": "INV-001", **values,
        }, format="json")
        self.assertEqual(response.status_code, 201, response.data)
        return response.data

    def test_manual_assets_profile_defaults_history_and_conflict(self):
        profile = self.client.post(self.base + "profiles/", {
            "client": self.site.client_id, "name": "Desktop", "category": "computer",
            "defaults": {"Support": "Next business day", "Rack": "Default"},
        }, format="json")
        self.assertEqual(profile.status_code, 201, profile.data)
        asset = self.create(category="computer", profile=profile.data["id"], attributes={"Rack": "Room 3"}, purchase_price="123.45")
        self.assertEqual(asset["effective_attributes"], {"Support": "Next business day", "Rack": "Room 3"})
        url = f'{self.base}assets/{asset["id"]}/'
        changed = self.client.patch(url, {"expected_version": 1, "state": "repair", "notes": "Fan broken"}, format="json")
        self.assertEqual(changed.status_code, 200, changed.data)
        self.assertEqual(changed.data["version"], 2)
        self.assertEqual(self.client.patch(url, {"expected_version": 1, "state": "disposed"}, format="json").status_code, 409)
        self.assertEqual(self.client.patch(url, {"state": "disposed"}, format="json").status_code, 409)
        self.assertEqual(Asset.objects.get(pk=asset["id"]).state, "repair")
        history = self.client.get(url + "history/").data
        self.assertEqual(history["count"], 2)
        self.assertEqual(history["results"][0]["changes"]["state"], {"before": "active", "after": "repair"})
        self.assertEqual(self.client.delete(url).status_code, 405)
        update_profile = self.client.patch(f'{self.base}profiles/{profile.data["id"]}/', {"expected_version": 1, "defaults": {"Support": "24/7", "Rack": "New default"}}, format="json")
        self.assertEqual(update_profile.status_code, 200, update_profile.data)
        self.assertEqual(self.client.get(url).data["effective_attributes"], {"Support": "24/7", "Rack": "Room 3"})
        self.assertEqual(self.client.patch(f'{self.base}profiles/{profile.data["id"]}/', {"expected_version": 1, "name": "Stale"}, format="json").status_code, 409)

    def test_source_link_unique_and_telemetry_does_not_overwrite(self):
        asset = self.create(agent=self.agent.agent_id, serial_number="MANUAL")
        self.assertEqual(asset["detected"]["name"], "PC-01")
        duplicate = self.client.post(self.base + "assets/", {"site": self.site.pk, "name": "Duplicate", "inventory_number": "INV-002", "agent": self.agent.agent_id}, format="json")
        self.assertEqual(duplicate.status_code, 400)
        self.agent.hostname = "PC-CHANGED"
        self.agent.save()
        loaded = self.client.get(f'{self.base}assets/{asset["id"]}/').data
        self.assertEqual(loaded["detected"]["name"], "PC-CHANGED")
        self.assertEqual(loaded["serial_number"], "MANUAL")
        self.assertEqual(loaded["name"], "Workstation")
        sources = self.client.get(self.base + "sources/", {"site": self.site.pk}).data
        self.assertEqual(sources["agents"][0]["asset__id"], asset["id"])
        snmp = self.create(inventory_number="PRINT-001", snmp_device=self.printer.pk, category="printer")
        self.assertNotIn("secret", str(snmp))
        self.printer.delete()
        self.assertIsNone(Asset.objects.get(pk=snmp["id"]).snmp_device_id)

    def test_validation_and_customer_boundaries(self):
        foreign_agent = baker.make("agents.Agent", site=self.other)
        foreign_profile = baker.make(DeviceProfile, client=self.other.client)
        cases = [
            {"agent": self.agent.agent_id, "snmp_device": self.printer.pk},
            {"agent": foreign_agent.agent_id}, {"profile": foreign_profile.pk},
            {"purchase_date": "2026-09-01", "warranty_until": "2025-01-01"},
            {"purchase_price": "-1"}, {"attributes": {"Bad": {"nested": "no"}}},
            {"attributes": {"": "empty key"}}, {"attributes": {" padded ": "no"}},
            {"attributes": {str(n): "v" for n in range(51)}},
            {"documentation_url": "javascript:alert(1)"}, {"notes": "a" * 20001},
        ]
        for extra in cases:
            with self.subTest(extra=extra):
                response = self.client.post(self.base + "assets/", {"site": self.site.pk, "name": "Bad", "inventory_number": "BAD", **extra}, format="json")
                self.assertEqual(response.status_code, 400, response.data)
        self.assertEqual(Asset.objects.count(), 0)

    def test_permissions_apply_to_assets_history_profiles_sources_and_export(self):
        visible = self.create()
        hidden = baker.make(Asset, site=self.other, inventory_number="HIDDEN", name="Hidden")
        baker.make(DeviceProfile, client=self.other.client, name="Hidden profile")
        user = self.create_user_with_roles(["can_list_sites"])
        user.role.can_view_sites.set([self.site])
        self.client.force_authenticate(user=user)
        self.assertEqual(self.client.get(self.base + "assets/").data["count"], 1)
        self.assertEqual(self.client.get(f"{self.base}assets/{hidden.pk}/").status_code, 404)
        self.assertEqual(self.client.get(f"{self.base}assets/{hidden.pk}/history/").status_code, 404)
        self.assertEqual(self.client.get(self.base + "profiles/").data, [])
        self.assertEqual(self.client.get(self.base + "sources/", {"site": self.other.pk}).status_code, 404)
        self.assertNotIn("HIDDEN", self.client.get(self.base + "export/").content.decode())
        self.assertEqual(self.client.post(self.base + "assets/", {}, format="json").status_code, 403)
        self.assertEqual(self.client.patch(f'{self.base}assets/{visible["id"]}/', {}, format="json").status_code, 403)
        user.role.can_manage_sites = True
        user.role.save()
        self.assertEqual(self.client.post(self.base + "assets/", {"site": self.other.pk, "name": "No", "inventory_number": "NO"}, format="json").status_code, 400)
        # Moving the technical source to a restricted site cannot expose it through the old asset.
        linked = baker.make(Asset, site=self.site, agent=self.agent, inventory_number="LINK")
        self.agent.site = self.other
        self.agent.save()
        self.assertEqual(self.client.get(f"{self.base}assets/{linked.pk}/").status_code, 404)

    def test_filtering_csv_and_transactional_audit(self):
        asset = self.create(name="=SUM(A1)", assigned_to="Alice", notes="line 1\nline 2")
        baker.make(Asset, site=self.site, inventory_number="OTHER", state="stock")
        self.assertEqual(self.client.get(self.base + "assets/", {"search": "Alice"}).data["count"], 1)
        self.assertEqual(self.client.get(self.base + "assets/", {"state": "stock"}).data["count"], 1)
        csv = self.client.get(self.base + "export/", {"search": "Alice"}).content.decode("utf-8-sig")
        self.assertIn("'=SUM(A1)", csv)
        self.assertNotIn("OTHER", csv)
        response = self.client.patch(f'{self.base}assets/{asset["id"]}/', {"expected_version": 1, "inventory_number": "OTHER"}, format="json")
        self.assertEqual(response.status_code, 400)
        self.assertEqual(AssetEvent.objects.filter(asset_id=asset["id"]).count(), 1)
        self.assertEqual(self.client.get(self.base + "assets/", {"site": "invalid"}).status_code, 400)


from django.test import SimpleTestCase


class SourceSerializerTests(SimpleTestCase):
    def test_source_links_use_agent_slug_but_snmp_primary_key(self):
        from types import SimpleNamespace
        from .views import source_serializer

        source = SimpleNamespace(
            pk=17, agent_id="agent-opaque-identifier", site_id=3,
            hostname="Server", monitoring_type="server", serial_number="SERIAL",
            name="Printer", device_type="printer", serial="SNMP-SERIAL",
        )
        request = object()
        with patch("qdt_inventory.views.AssetSerializer") as serializer:
            source_serializer(request, source, "agent")
            self.assertEqual(serializer.call_args.kwargs["data"]["agent"], source.agent_id)
            self.assertEqual(serializer.call_args.kwargs["data"]["inventory_number"], "PC-17")
            self.assertEqual(serializer.call_args.kwargs["context"], {"request": request})
            source_serializer(request, source, "snmp_device")
            self.assertEqual(serializer.call_args.kwargs["data"]["snmp_device"], 17)
            self.assertEqual(serializer.call_args.kwargs["data"]["inventory_number"], "SNMP-17")


class AttachmentDiagnosticsTests(SimpleTestCase):
    def test_failure_categories_are_logged_without_sensitive_values(self):
        from unittest.mock import patch
        from cryptography.fernet import Fernet
        from .attachments import cipher, decrypt, EncryptionUnavailable
        secret = Fernet.generate_key()
        cases = [(PermissionError(), "cannot be read"), (b"invalid-secret", "invalid Fernet format")]
        for value, expected in cases:
            with patch("qdt_inventory.attachments.Path.read_bytes", side_effect=value if isinstance(value, Exception) else None, return_value=value):
                with self.assertLogs("qdt_inventory.attachments", level="ERROR") as logs:
                    with self.assertRaises(EncryptionUnavailable):
                        cipher()
                self.assertIn(expected, logs.output[0])
                self.assertNotIn("invalid-secret", str(logs.output))
        with patch("qdt_inventory.attachments.Path.read_bytes", return_value=secret):
            token = Fernet(Fernet.generate_key()).encrypt(b"private document")
            with self.assertLogs("qdt_inventory.attachments", level="ERROR") as logs:
                with self.assertRaises(EncryptionUnavailable):
                    decrypt(token)
            self.assertIn("key mismatch or damaged ciphertext", logs.output[0])
            self.assertNotIn(secret.decode(), str(logs.output))
            self.assertNotIn(token.decode(), str(logs.output))


class MaintenanceDigestTaskTests(TacticalTestCase):
    def setUp(self):
        self.setup_coresettings()
        self.site = baker.make("clients.Site")

    @patch("core.models.CoreSettings.send_mail", return_value=("ok", True))
    def test_digest_sends_once_then_dedupes_until_date_changes(self, mock_send):
        from django.utils import timezone
        from .tasks import LOOKAHEAD_DAYS, send_maintenance_due_digest

        due = timezone.localdate() + timezone.timedelta(days=5)
        asset = baker.make(
            Asset, site=self.site, inventory_number="INV-100",
            name="Switch", warranty_until=due,
        )

        send_maintenance_due_digest()
        mock_send.assert_called_once()
        self.assertIn("INV-100", mock_send.call_args.kwargs["body"])
        asset.refresh_from_db()
        self.assertEqual(asset.warranty_notified_for, due)

        # unchanged due date: no second email
        send_maintenance_due_digest()
        mock_send.assert_called_once()

        # moving the date (but still within the lookahead) re-arms the reminder
        pushed_out = due + timezone.timedelta(days=3)
        asset.warranty_until = pushed_out
        asset.save()
        send_maintenance_due_digest()
        self.assertEqual(mock_send.call_count, 2)
        asset.refresh_from_db()
        self.assertEqual(asset.warranty_notified_for, pushed_out)

        # pushing it beyond the lookahead window suppresses the reminder again
        far_out = timezone.localdate() + timezone.timedelta(days=LOOKAHEAD_DAYS + 30)
        asset.warranty_until = far_out
        asset.warranty_notified_for = None
        asset.save()
        send_maintenance_due_digest()
        self.assertEqual(mock_send.call_count, 2)

    @patch("core.models.CoreSettings.send_mail", return_value=("ok", True))
    def test_digest_skips_retired_assets(self, mock_send):
        from django.utils import timezone
        from .tasks import send_maintenance_due_digest

        baker.make(
            Asset, site=self.site, inventory_number="INV-200",
            name="Old PC", state="retired",
            warranty_until=timezone.localdate() + timezone.timedelta(days=1),
        )

        send_maintenance_due_digest()
        mock_send.assert_not_called()
