"""Matrix alert channel CRUD/history: Django and native Go must return identical bodies and DB state.

Wire into compare_django.py with:
    from compare_matrix_channels import run as compare_matrix_channels
    compare_matrix_channels(seed, go_request, snapshot)
"""
import hashlib
import json
from datetime import datetime, timezone
from uuid import UUID


def run(seed, go_request, snapshot):
    from accounts.models import Role
    from alerts.models import Alert, MatrixChannel, MatrixDelivery
    from core.models import GlobalKVStore
    from django.db import connection
    from rest_framework.test import APIClient

    fixed = datetime(2024, 1, 2, 3, 4, 5, 123400, tzinfo=timezone.utc)

    def setup(perms=()):
        MatrixDelivery.objects.all().delete()
        MatrixChannel.objects.all().delete()
        GlobalKVStore.objects.filter(name__in=["mx_ok", "mx_empty", "mx_dup"]).delete()
        Alert.objects.filter(id__in=[51, 52]).delete()
        seed()
        GlobalKVStore.objects.bulk_create([GlobalKVStore(name="mx_ok", value="secret"), GlobalKVStore(name="mx_empty", value=" "),
                                           GlobalKVStore(name="mx_dup", value="a"), GlobalKVStore(name="mx_dup", value="b")])
        MatrixChannel.objects.bulk_create([
            MatrixChannel(id=51, name="Beta", homeserver="https://matrix.example.test", room_id="!a:example.test", token_key="mx_ok",
                          enabled=True, severities=["error", "warning"]),
            MatrixChannel(id=52, name="Alpha", homeserver="https://matrix.example.test/", room_id="!b:example.test", token_key="mx_ok",
                          send_resolved=False, severities=["info"]),
        ])
        Alert.objects.bulk_create([Alert(id=51, message="a"), Alert(id=52, message="b")])
        MatrixDelivery.objects.bulk_create(
            [MatrixDelivery(id=60 + i, channel_id=51, alert_id=51 if i % 2 else 52, event=f"e{i}", body="x",
                            transaction_id=UUID(int=60 + i), sent_at=fixed if i % 3 else None, last_error="" if i % 3 else "boom")
             for i in range(1, 36)])
        Role.objects.filter(pk=1).update(**{"can_view_core_settings": False, "can_edit_core_settings": False,
                                            "can_view_global_keystore": False, **{p: True for p in perms}})
        # Explicit-id bulk_create leaves the sequence behind; both sides must get the same new id.
        with connection.cursor() as cursor:
            cursor.execute("SELECT setval(pg_get_serial_sequence('alerts_matrixchannel','id'),100,false)")

    def state():
        return (list(MatrixChannel.objects.order_by("id").values()), snapshot())

    def compare(method, path, body, uid=1, perms=()):
        setup(perms)
        client = APIClient(raise_request_exception=False)
        client.credentials(HTTP_AUTHORIZATION="Token " + hashlib.sha256(f"contract-user-{uid}".encode()).hexdigest())
        response = client.generic(method, path, data=json.dumps(body) if body is not None else "", content_type="application/json")
        expected_body = json.loads(response.content) if response.content and response.status_code < 500 else None
        expected = state()
        setup(perms)
        actual = go_request(method, path, body, user_id=uid)
        assert actual == (response.status_code, expected_body), (method, path, body, uid, perms, response.status_code, expected_body, actual)
        # New rows get serial ids that differ only by sequence position; compare the data itself.
        assert state() == expected, (method, path, body, uid, perms)

    good = {"name": " New ", "homeserver": "https://matrix.example.test", "room_id": "!c:example.test", "token_key": "mx_ok",
            "enabled": True, "severities": ["error", "info"], "send_resolved": False}
    bodies = [
        good, {**good, "enabled": "yes", "send_resolved": 0}, {k: v for k, v in good.items() if k not in ("enabled", "send_resolved")},
        {}, {"severities": []}, {**good, "severities": None}, {**good, "severities": "error"}, {**good, "severities": ["bad", 1, None]},
        {**good, "name": ""}, {**good, "name": None}, {**good, "name": "x" * 121}, {**good, "name": [1]}, {**good, "name": 5},
        {**good, "homeserver": "nonsense"}, {**good, "homeserver": "http://matrix.example.test"}, {**good, "homeserver": "https://matrix.example.test/path"},
        {**good, "homeserver": "https://user:pw@matrix.example.test"}, {**good, "homeserver": "https://matrix.example.test?x=1"},
        {**good, "homeserver": "https://matrix.example.test:8448"}, {**good, "homeserver": "https://localhost"},
        {**good, "homeserver": "https://matrix.example.test/#f"}, {**good, "homeserver": "https://" + "a" * 500 + ".test"},
        {**good, "room_id": "room"}, {**good, "room_id": "!a:b/c"}, {**good, "room_id": "!a b:c"}, {**good, "room_id": "!a:b:c"},
        {**good, "token_key": "missing"}, {**good, "token_key": "mx_empty"}, {**good, "token_key": "mx_dup"},
        {**good, "token_key": "a b"}, {**good, "token_key": "{x}"}, {**good, "token_key": "k" * 26}, {**good, "token_key": ""},
        {**good, "enabled": None}, {**good, "enabled": "maybe"}, {**good, "send_resolved": []},
    ]
    count = 0
    for method, path in [("POST", "/alerts/channels/matrix/"), ("PUT", "/alerts/channels/matrix/51/")]:
        for body in bodies:
            compare(method, path, body)
            count += 1
    for method, path, body in [
        ("PUT", "/alerts/channels/matrix/999/", good), ("PUT", "/alerts/channels/matrix/999/", {}),
        ("GET", "/alerts/channels/matrix/", None), ("GET", "/alerts/channels/matrix/51/history/", None),
        ("GET", "/alerts/channels/matrix/52/history/", None), ("GET", "/alerts/channels/matrix/999/history/", None),
        ("POST", "/alerts/channels/matrix/", [1]), ("POST", "/alerts/channels/matrix/", None),
    ]:
        compare(method, path, body)
        count += 1
    # Permission matrix: GET needs view, writes need edit + keystore, history needs view.
    for uid, perms in [(2, ()), (2, ("can_view_core_settings",)), (2, ("can_edit_core_settings",)),
                       (2, ("can_view_core_settings", "can_view_global_keystore")),
                       (2, ("can_edit_core_settings", "can_view_global_keystore")),
                       (3, ()), (4, ()), (5, ()), (6, ())]:
        for method, path, body in [("GET", "/alerts/channels/matrix/", None), ("POST", "/alerts/channels/matrix/", good),
                                   ("PUT", "/alerts/channels/matrix/51/", good), ("GET", "/alerts/channels/matrix/51/history/", None)]:
            compare(method, path, body, uid, perms)
            count += 1
    setup()
    print(f"Matrix channel contracts: {count} comparisons passed")
    return count
