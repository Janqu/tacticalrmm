"""Push-token registration: ownership, handover and deletion against Django."""

import hashlib
import json
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timezone


def run(seed, go_request, snapshot):
    from agents.models import PushToken
    from rest_framework.test import APIClient

    fixed = datetime(2024, 1, 2, tzinfo=timezone.utc)
    path = "/agents/push-token/"

    def setup():
        seed()
        PushToken.objects.bulk_create([
            PushToken(token="owned", user_id=1, platform="ios"),
            PushToken(token="other", user_id=2, platform="android"),
        ])
        PushToken.objects.update(created_at=fixed)

    def state():
        rows = list(PushToken.objects.order_by("token").values("token", "user_id", "platform", "created_at"))
        for row in rows:
            if row["token"] not in ("owned", "other"):
                assert abs((datetime.now(timezone.utc) - row["created_at"]).total_seconds()) < 30
                row["created_at"] = "new"
        return rows

    cases = [
        ("POST", {"token": "new", "platform": "ios"}),
        ("POST", {"token": "new"}),
        ("POST", {"token": "owned", "platform": "android"}),
        ("POST", {"token": "other"}),
        ("POST", {"token": "  token  ", "platform": " ios "}),
        ("POST", {"token": "é" * 255, "platform": "x" * 10}),
        ("POST", {"token": "new", "user": 3, "user_id": 3, "created_at": "2000-01-01"}),
        ("POST", {}), ("POST", {"token": ""}), ("POST", {"token": None}),
        ("DELETE", {"token": "owned"}), ("DELETE", {"token": "other"}),
        ("DELETE", {"token": "missing"}), ("DELETE", {}),
        ("DELETE", {"token": ""}), ("DELETE", {"token": None}),
    ]
    count = 0
    try:
        for user_id in (1, 2, 3, 5, 6):
            for method, body in cases:
                setup()
                client = APIClient(raise_request_exception=False)
                token = hashlib.sha256(f"contract-user-{user_id}".encode()).hexdigest()
                client.credentials(HTTP_AUTHORIZATION="Token " + token)
                response = client.generic(method, path, json.dumps(body), content_type="application/json")
                expected = response.status_code, json.loads(response.content)
                expected_rows, expected_snapshot = state(), snapshot()
                setup()
                actual = go_request(method, path, body, user_id=user_id)
                assert actual == expected, (method, body, user_id, expected, actual)
                assert state() == expected_rows, (method, body, user_id, expected_rows, state())
                assert snapshot() == expected_snapshot, "unexpected account/audit side effect"
                count += 1

        setup()
        before = state()
        for body in ({"token": []}, {"token": True}, {"token": 123}, {"token": "x" * 256},
                     {"token": "a\x00b"}, {"token": "owned", "platform": None},
                     {"token": "owned", "platform": "x" * 11}):
            assert go_request("POST", path, body)[0] == 400
            assert state() == before

        # Sequential account switching cannot let the old owner remove the token.
        assert go_request("POST", path, {"token": "owned"}, user_id=2) == (200, "ok")
        assert go_request("DELETE", path, {"token": "owned"}, user_id=1) == (200, "ok")
        assert PushToken.objects.get(token="owned").user_id == 2
        assert PushToken.objects.get(token="owned").created_at == fixed

        with ThreadPoolExecutor(max_workers=8) as pool:
            responses = list(pool.map(lambda _: go_request("POST", path, {"token": "concurrent"}), range(16)))
        assert all(response == (200, "ok") for response in responses), responses
        assert PushToken.objects.filter(token="concurrent").count() == 1
        print(f"Push token contracts: {count} Django comparisons plus validation, handover and concurrency checks passed")
    finally:
        seed()
