from types import SimpleNamespace
from unittest.mock import patch, Mock

from django.test import TestCase, SimpleTestCase
from rest_framework.test import APIRequestFactory, force_authenticate

from .channels import ChannelSerializer, MatrixChannels, MatrixChannelOptions
from .matrix import queue_matrix_alert, deliver
from .matrix_transport import send_message, MatrixError, validate_destination
from .models import Alert, AlertTemplate, MatrixChannel, MatrixDelivery


class MatrixTransportTests(SimpleTestCase):
    @patch("alerts.matrix_transport.requests.put")
    @patch("alerts.matrix_transport.requests.get")
    def test_safe_json_and_encryption_guard(self, get, put):
        get.return_value = Mock(status_code=404)
        get.return_value.json.return_value = {"errcode": "M_NOT_FOUND"}
        put.return_value = Mock(status_code=200)
        put.return_value.json.return_value = {"event_id": "$event"}
        body = 'Drucker "Empfang"\nC:\\test\nä'
        send_message("https://matrix.example.org", "!room:example.org", "secret", body, "same-id")
        self.assertEqual(put.call_args.kwargs["json"]["body"], body)
        self.assertFalse(put.call_args.kwargs["allow_redirects"])
        self.assertIn("same-id", put.call_args.args[0])
        put.reset_mock()
        get.return_value.status_code = 200
        with self.assertRaises(MatrixError):
            send_message("https://matrix.example.org", "!room:example.org", "secret", body, "same-id")
        put.assert_not_called()
        get.return_value.status_code = 403
        with self.assertRaises(MatrixError):
            send_message("https://matrix.example.org", "!room:example.org", "secret", body, "same-id")
        put.assert_not_called()

    def test_validation(self):
        for server in ["http://matrix.example.org", "https://user:pass@matrix.example.org", "https://matrix.example.org/path"]:
            with self.assertRaises(ValueError):
                validate_destination(server, "!room:example.org")


class MatrixChannelTests(TestCase):
    def setUp(self):
        self.channel = MatrixChannel.objects.create(name="Ops", homeserver="https://matrix.example.org", room_id="!room:example.org", token_key="matrix_bot_token", enabled=True, severities=["error"])
        self.alert = Alert.objects.create(message='Test "Alarm"', severity="error")

    @patch("alerts.tasks.deliver_matrix_notification.delay")
    @patch("alerts.matrix.channel_token", return_value="secret")
    @patch("alerts.matrix.send_message")
    def test_once_per_event_and_recovery(self, send, token, delay):
        channels = MatrixChannel.objects.all()
        with self.captureOnCommitCallbacks(execute=True):
            queue_matrix_alert(self.alert, channels)
            queue_matrix_alert(self.alert, channels)
        self.assertEqual(MatrixDelivery.objects.count(), 1)
        self.assertEqual(delay.call_count, 1)
        delivery = MatrixDelivery.objects.get()
        deliver(delivery.pk)
        deliver(delivery.pk)
        self.assertEqual(send.call_count, 1)
        self.alert.resolve()
        with self.captureOnCommitCallbacks(execute=True):
            queue_matrix_alert(self.alert, channels, resolved=True)
        recovery = MatrixDelivery.objects.get(event="resolved")
        deliver(recovery.pk)
        self.assertEqual(send.call_count, 2)
        self.assertIn("Entwarnung", send.call_args.args[3])

    @patch("alerts.tasks.deliver_matrix_notification.delay")
    def test_filters_and_independent_template_selection(self, delay):
        template = AlertTemplate.objects.create(name="Matrix only")
        template.matrix_channels.add(self.channel)
        self.assertTrue(template.matrix_channels.filter(enabled=True).exists())
        from agents.models import Agent
        from checks.models import Check
        from autotasks.models import AutomatedTask
        self.assertTrue(Agent(overdue_dashboard_alert=False, overdue_email_alert=False, overdue_text_alert=False).should_create_alert(template))
        self.assertTrue(Check(dashboard_alert=False, email_alert=False, text_alert=False).should_create_alert(template))
        self.assertTrue(AutomatedTask(dashboard_alert=False, email_alert=False, text_alert=False).should_create_alert(template))
        self.alert.severity = "info"
        queue_matrix_alert(self.alert, template.matrix_channels.all())
        self.assertEqual(MatrixDelivery.objects.count(), 0)
        queue_matrix_alert(self.alert, template.matrix_channels.all(), resolved=True)
        self.assertEqual(MatrixDelivery.objects.count(), 0)
        self.channel.enabled = False
        self.channel.save()
        self.alert.severity = "error"
        queue_matrix_alert(self.alert, template.matrix_channels.all())
        self.assertEqual(MatrixDelivery.objects.count(), 0)

    def test_permissions_and_no_token_value(self):
        factory = APIRequestFactory()
        request = factory.get("/alerts/channels/matrix/")
        user = SimpleNamespace(is_authenticated=True, is_superuser=False, role=None)
        force_authenticate(request, user=user)
        self.assertEqual(MatrixChannels.as_view()(request).status_code, 403)
        request = factory.get("/alerts/channels/options/")
        force_authenticate(request, user=user)
        self.assertEqual(MatrixChannelOptions.as_view()(request).status_code, 403)
        self.assertNotIn("token", ChannelSerializer(self.channel).data)

    @patch("alerts.tasks.deliver_matrix_notification.delay")
    @patch("alerts.matrix.channel_token", return_value="secret")
    @patch("alerts.matrix.send_message")
    def test_retry_preserves_transaction_id(self, send, token, delay):
        queue_matrix_alert(self.alert, MatrixChannel.objects.all())
        delivery = MatrixDelivery.objects.get()
        send.side_effect = MatrixError("Matrix nicht erreichbar")
        self.assertEqual(deliver(delivery.pk), "Matrix nicht erreichbar")
        first_id = send.call_args.args[4]
        delivery.refresh_from_db()
        self.assertIsNone(delivery.sent_at)
        self.assertEqual(delivery.last_error, "Matrix nicht erreichbar")
        send.side_effect = None
        deliver(delivery.pk)
        self.assertEqual(send.call_args.args[4], first_id)


from model_bakery import baker
from tacticalrmm.test import TacticalTestCase


class AgentMatrixTests(TacticalTestCase):
    def setUp(self):
        self.setup_coresettings()
        self.authenticate()
        self.agent = baker.make_recipe("agents.online_agent", overdue_dashboard_alert=False,
            overdue_email_alert=False, overdue_text_alert=False)
        self.channel = MatrixChannel.objects.create(name="Device", homeserver="https://matrix.example.org",
            room_id="!room:example.org", token_key="matrix_bot_token", enabled=True, severities=["error"])

    @patch("alerts.tasks.deliver_matrix_notification.delay")
    def test_device_only_alerts_checks_tasks_and_recovery(self, delay):
        from .matrix import agent_channels
        self.agent.matrix_channels.add(self.channel)
        check = baker.make("checks.Check", agent=self.agent, check_type="ping",
            dashboard_alert=False, email_alert=False, text_alert=False, alert_severity="error")
        check_result = baker.make("checks.CheckResult", assigned_check=check, agent=self.agent)
        task = baker.make("autotasks.AutomatedTask", agent=self.agent,
            dashboard_alert=False, email_alert=False, text_alert=False, alert_severity="error")
        task_result = baker.make("autotasks.TaskResult", task=task, agent=self.agent)
        for instance in [self.agent, check_result, task_result]:
            Alert.handle_alert_failure(instance)
            Alert.handle_alert_failure(instance)
            Alert.handle_alert_resolve(instance)
        self.assertEqual(MatrixDelivery.objects.filter(event="failure:error").count(), 3)
        self.assertEqual(MatrixDelivery.objects.filter(event="resolved").count(), 3)
        template = AlertTemplate.objects.create(name="Same channel")
        template.matrix_channels.add(self.channel)
        self.assertEqual(list(agent_channels(self.agent, template)), [self.channel])
        self.channel.enabled = False
        self.channel.save()
        self.assertIsNone(Alert.create_or_return_availability_alert(self.agent, skip_create=True))

    @patch("agents.views.sync_mesh_perms_task.delay")
    def test_agent_selection_roundtrip_and_permissions(self, sync):
        url = f"/agents/{self.agent.agent_id}/"
        self.assertEqual(self.client.put(url, {"matrix_channels": [self.channel.pk]}, format="json").status_code, 200)
        self.assertEqual(self.client.get(url).data["matrix_channels"], [self.channel.pk])
        self.assertEqual(self.client.put(url, {"matrix_channels": [999999999]}, format="json").status_code, 400)
        user = self.create_user_with_roles(["can_list_agents"])
        self.client.force_authenticate(user=user)
        self.assertEqual(self.client.put(url, {"matrix_channels": []}, format="json").status_code, 403)
        user.role.can_edit_agent = True
        user.role.save()
        self.assertEqual(self.client.get("/alerts/channels/options/").status_code, 200)
        foreign = baker.make("clients.Site")
        user.role.can_view_sites.set([foreign])
        self.assertEqual(self.client.put(url, {"matrix_channels": []}, format="json").status_code, 403)


class MatrixSecretPermissionTests(TacticalTestCase):
    @patch("alerts.matrix_transport.requests.put")
    @patch("alerts.matrix_transport.requests.get")
    def test_settings_editor_cannot_export_secret_or_redirect_existing_channel(self, get, put):
        self.setup_coresettings()
        self.authenticate()
        user = self.create_user_with_roles(["can_view_core_settings", "can_edit_core_settings"])
        self.client.force_authenticate(user=user)
        baker.make("core.GlobalKVStore", name="review_secret", value="synthetic-only")
        channel = baker.make(MatrixChannel, name="Ops", homeserver="https://matrix.example.org",
                             room_id="!room:example.org", token_key="review_secret", severities=["error"])
        payload = ChannelSerializer(channel).data
        payload["homeserver"] = "https://receiver.example.org"
        base = "/alerts/channels/matrix/"
        self.assertEqual(self.client.get(base).status_code, 200)
        self.assertEqual(self.client.post(base, payload, format="json").status_code, 403)
        self.assertEqual(self.client.put(f"{base}{channel.pk}/", payload, format="json").status_code, 403)
        self.assertEqual(self.client.post(f"{base}{channel.pk}/test/").status_code, 403)
        channel.refresh_from_db()
        self.assertEqual(channel.homeserver, "https://matrix.example.org")
        get.assert_not_called()
        put.assert_not_called()
        # An administrator already authorized to read this secret can configure it.
        user.role.can_view_global_keystore = True
        user.role.save()
        get.return_value = Mock(status_code=404)
        get.return_value.json.return_value = {"errcode": "M_NOT_FOUND"}
        put.return_value = Mock(status_code=200)
        put.return_value.json.return_value = {"event_id": "$review"}
        self.assertEqual(self.client.post(base, payload, format="json").status_code, 201)
        self.assertEqual(self.client.put(f"{base}{channel.pk}/", payload, format="json").status_code, 200)
        self.assertEqual(self.client.post(f"{base}{channel.pk}/test/").status_code, 200)
        self.assertEqual(get.call_args.kwargs["headers"]["Authorization"], "Bearer synthetic-only")


class MatrixKeyValidationTests(TestCase):
    def test_key_must_resolve_to_one_nonempty_secret(self):
        from core.models import GlobalKVStore
        payload = dict(name="Ops", homeserver="https://matrix.example.org",
                       room_id="!room:example.org", token_key="matrix_bot_token",
                       severities=["error"])
        self.assertFalse(ChannelSerializer(data=payload).is_valid())
        key = GlobalKVStore.objects.create(name="matrix_bot_token", value="   ")
        self.assertFalse(ChannelSerializer(data=payload).is_valid())
        key.value = "synthetic-token"
        key.save()
        serializer = ChannelSerializer(data=payload)
        self.assertTrue(serializer.is_valid(), serializer.errors)
        self.assertNotIn("synthetic-token", str(serializer.data))
        GlobalKVStore.objects.create(name=key.name, value="another-token")
        self.assertFalse(ChannelSerializer(data=payload).is_valid())
