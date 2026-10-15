"""AI chat sessions CRUD/validation and ai-chat/openai pre-LLM gates against Django.

Session IDs and timestamps are generated per run, so created sessions are compared
by shape. Cases where Django raises a 500 (title null or longer than 255
characters) are asserted Go-only: Go answers 400 and stores nothing. No case
reaches an LLM: the chat/generate cases stop at the feature, permission,
validation and missing-key gates.
"""

import hashlib
import json
import re
import uuid
from datetime import datetime, timezone

UUID = re.compile(r"^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
TIME = re.compile(r"^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d{6})?Z$")
OWN = "11111111-1111-4111-8111-111111111111"
OTHER = "22222222-2222-4222-8222-222222222222"


def normalize(body, known=(OWN, OTHER)):
    if isinstance(body, list):
        return [normalize(item, known) for item in body]
    if isinstance(body, dict):
        out = {}
        for key, value in body.items():
            if key in ("created_at", "updated_at") and isinstance(value, str):
                assert TIME.match(value), value
                value = "timestamp"
            elif key == "id" and isinstance(value, str) and value not in known:
                assert UUID.match(value), value
                value = "new-uuid"
            elif key == "id" and isinstance(value, int):
                value = "message-id"
            out[key] = normalize(value, known)
        return out
    return body


def run(seed, go_request, snapshot):
    from core.models import AIChatMessage, AIChatSession, CoreSettings
    from rest_framework.test import APIClient

    fixed = datetime(2024, 1, 2, tzinfo=timezone.utc)

    def setup(enabled=True, token=""):
        seed()
        CoreSettings.objects.update(ai_chat_enabled=enabled, open_ai_token=token)
        AIChatSession.objects.bulk_create([
            AIChatSession(id=uuid.UUID(OWN), user_id=1, title="Eigene"),
            AIChatSession(id=uuid.UUID(OTHER), user_id=5, title="Fremde"),
        ])
        AIChatSession.objects.update(created_at=fixed, updated_at=fixed)
        AIChatMessage.objects.bulk_create([
            AIChatMessage(session_id=OWN, role="user", content="hallo"),
            AIChatMessage(session_id=OWN, role="assistant", content="hi", tool_calls={"executed_tools": []}),
            AIChatMessage(session_id=OTHER, role="user", content="geheim"),
        ])

    def state():
        sessions = sorted(
            (str(s.user_id), s.title, s.id in (uuid.UUID(OWN), uuid.UUID(OTHER)))
            for s in AIChatSession.objects.all()
        )
        messages = sorted(AIChatMessage.objects.values_list("session_id", "role", "content"))
        return sessions, [(str(a), b, c) for a, b, c in messages]

    base = "/core/ai-chat/sessions/"
    cases = [
        ("GET", base, None), ("HEAD", base, None), ("PUT", base, {}),
        ("POST", base, {}), ("POST", base, {"title": "Neu"}), ("POST", base, {"title": 123}),
        ("POST", base, {"title": True}), ("POST", base, {"title": "é" * 255}), ("POST", base, {"user": 5, "title": "x"}),
        ("GET", base + OWN + "/", None), ("GET", base + OTHER + "/", None),
        ("GET", base + "33333333-3333-4333-8333-333333333333/", None),
        ("DELETE", base + OWN + "/", None), ("DELETE", base + OTHER + "/", None), ("PATCH", base + OWN + "/", {}),
        ("POST", "/core/ai-chat/", {"messages": [{"role": "user", "content": "x"}]}),
        ("POST", "/core/ai-chat/", {"messages": "x"}), ("POST", "/core/ai-chat/", {"messages": None}),
        ("POST", "/core/ai-chat/", {"messages": [{"role": "user", "content": "x" * 4001}]}),
        ("POST", "/core/ai-chat/", {"messages": [{"role": "user", "content": "x"}] * 51}),
        ("GET", "/core/ai-chat/", None),
        ("POST", "/core/openai/generate/", {"prompt": "x"}), ("POST", "/core/openai/generate/", {}),
    ]
    count = 0
    try:
        for enabled in (True, False):
            for user_id in (1, 2, 3, 5):
                for method, path, body in cases:
                    setup(enabled)
                    client = APIClient(raise_request_exception=False)
                    token = hashlib.sha256(f"contract-user-{user_id}".encode()).hexdigest()
                    client.credentials(HTTP_AUTHORIZATION="Token " + token)
                    kwargs = {"content_type": "application/json"} if body is not None else {}
                    response = client.generic(method, path, json.dumps(body) if body is not None else "", **kwargs)
                    expected_body = json.loads(response.content) if response.content else None
                    expected = response.status_code, normalize(expected_body)
                    expected_rows, expected_snapshot = state(), snapshot()
                    setup(enabled)
                    status, actual_body = go_request(method, path, body, user_id=user_id)
                    actual = status, normalize(actual_body)
                    assert actual == expected, (enabled, user_id, method, path, body, expected, actual)
                    assert state() == expected_rows, (enabled, user_id, method, path, expected_rows, state())
                    assert snapshot() == expected_snapshot, "unexpected account/audit side effect"
                    count += 1

        # Django fails with a 500 here; Go rejects with 400 and stores nothing.
        for body in ({"title": None}, {"title": "x" * 256}):
            setup()
            before = state()
            status, _ = go_request("POST", base, body)
            assert status == 400 and state() == before, (body, status)
        print(f"AI chat contracts: {count} Django comparisons plus Go-only validation checks passed")
    finally:
        seed()
