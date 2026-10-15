#!/usr/bin/env python3
"""SSO (ee/sso + allauth headless) contracts: Django vs the Go API.

Run with the Django virtualenv against a loopback PostgreSQL *_test database
and loopback Redis. A local fake OpenID provider (RS256, PKCE) serves both
backends; no real IdP or license service is contacted.

  ../tacticalrmm/.venv/bin/python tools/compare_sso.py \
      --dsn postgresql://postgres:trmm-test-only@127.0.0.1:55447/trmm_go_test \
      --go-binary /tmp/tacticalrmm-go-api --redis-url redis://127.0.0.1:56379/0

Compared: provider CRUD, SSO settings, account disconnect (status, body, DB
and audit) and the OIDC login outcomes (users, email addresses, social
accounts, Knox token response, login audit). Documented Go deviations are
asserted Go-only: masked client secrets, explicit rejection where allauth
would show a signup form, and refusing dashboard-blocked accounts.
"""

import argparse
import base64
import hashlib
import http.cookies
import json
import os
import re
import socket
import subprocess
import sys
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid
from datetime import datetime, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from unittest.mock import patch

ORIGIN = "https://rmm.example.com"
API = "https://api.example.com"
CALLBACK = ORIGIN + "/account/provider/callback"
MASK = "••••••••"


class FakeIdP:
    """OpenID provider + license check endpoint on 127.0.0.1."""

    def __init__(self):
        from cryptography.hazmat.primitives.asymmetric import rsa
        import jwt

        self.jwt = jwt
        self.key = rsa.generate_private_key(public_exponent=65537, key_size=2048)
        self.codes = {}
        self.claims = {}
        idp = self

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *args):
                pass

            def reply(self, status, body):
                data = json.dumps(body).encode()
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            def do_GET(self):
                if self.path == "/.well-known/openid-configuration":
                    base = idp.base
                    return self.reply(200, {
                        "issuer": base, "authorization_endpoint": base + "/authorize",
                        "token_endpoint": base + "/token", "userinfo_endpoint": base + "/userinfo",
                        "jwks_uri": base + "/jwks", "id_token_signing_alg_values_supported": ["RS256"],
                        "token_endpoint_auth_methods_supported": ["client_secret_basic", "client_secret_post"]})
                if self.path == "/jwks":
                    jwk = json.loads(jwt.algorithms.RSAAlgorithm.to_jwk(idp.key.public_key()))
                    jwk.update(kid="k1", alg="RS256", use="sig")
                    return self.reply(200, {"keys": [jwk]})
                if self.path == "/userinfo":
                    token = self.headers.get("Authorization", "").removeprefix("Bearer ")
                    entry = idp.codes.get(("access", token))
                    return self.reply(200, entry) if entry else self.reply(401, {})
                self.reply(404, {})

            def do_POST(self):
                body = self.rfile.read(int(self.headers.get("Content-Length", 0)))
                if self.path == "/api/v2/checktoken":
                    return self.reply(200 if json.loads(body)["token"] == "valid-token" else 400, {})
                if self.path != "/token":
                    return self.reply(404, {})
                form = dict(urllib.parse.parse_qsl(body.decode()))
                auth = self.headers.get("Authorization", "")
                if auth.startswith("Basic "):
                    client, _, secret = base64.b64decode(auth[6:]).decode().partition(":")
                    client, secret = urllib.parse.unquote(client), urllib.parse.unquote(secret)
                else:
                    client, secret = form.get("client_id"), form.get("client_secret")
                grant = idp.codes.pop(form.get("code"), None)
                if not grant or client != "client" or secret != "s3cret":
                    return self.reply(400, {"error": "invalid_grant"})
                verifier = form.get("code_verifier", "")
                challenge = base64.urlsafe_b64encode(hashlib.sha256(verifier.encode()).digest()).rstrip(b"=").decode()
                if challenge != grant["code_challenge"]:
                    return self.reply(400, {"error": "invalid_grant", "error_description": "pkce"})
                access = uuid.uuid4().hex
                idp.codes[("access", access)] = grant["claims"]
                now = int(time.time())
                id_claims = {"iss": idp.base, "aud": "client", "sub": grant["claims"]["sub"], "iat": now, "exp": now + 300}
                if grant.get("nonce"):
                    id_claims["nonce"] = grant["nonce"]
                id_token = jwt.encode(id_claims, idp.key, algorithm="RS256", headers={"kid": "k1"})
                self.reply(200, {"access_token": access, "token_type": "Bearer", "expires_in": 300, "id_token": id_token})

        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.base = f"http://127.0.0.1:{self.server.server_address[1]}"
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def authorize(self, location, claims):
        """Act as the IdP's authorize page: issue a code for these claims."""
        url = urllib.parse.urlsplit(location)
        assert url.scheme + "://" + url.netloc == self.base and url.path == "/authorize", location
        params = dict(urllib.parse.parse_qsl(url.query))
        assert params["client_id"] == "client" and params["response_type"] == "code", params
        assert params.get("code_challenge_method") == "S256", "PKCE missing"
        code = uuid.uuid4().hex
        self.codes[code] = {"claims": claims, "code_challenge": params["code_challenge"], "nonce": params.get("nonce")}
        return params, code


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--dsn", required=True)
    parser.add_argument("--go-binary", required=True, type=Path)
    parser.add_argument("--redis-url", default="redis://127.0.0.1:56379/0")
    args = parser.parse_args()
    url = urllib.parse.urlsplit(args.dsn)
    database = url.path.removeprefix("/")
    if (url.scheme not in {"postgres", "postgresql"} or url.hostname not in {"localhost", "127.0.0.1", "::1"}
            or not database.endswith("_test") or url.query or url.fragment):
        parser.error("Use a loopback PostgreSQL URL with a *_test database")
    if urllib.parse.urlsplit(args.redis_url).hostname not in {"localhost", "127.0.0.1", "::1"}:
        parser.error("Use a loopback Redis URL")
    binary = args.go_binary.resolve(strict=True)

    sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "tacticalrmm"))
    os.environ["GHACTIONS"] = "yes"
    os.environ["DJANGO_SETTINGS_MODULE"] = "tacticalrmm.settings"
    from django.conf import settings

    settings.LOGGING_CONFIG = None
    settings.CACHES = {"default": {"BACKEND": "django.core.cache.backends.locmem.LocMemCache"}}
    settings.DATABASES = {"default": {
        "ENGINE": "django.db.backends.postgresql", "NAME": database,
        "USER": urllib.parse.unquote(url.username or ""), "PASSWORD": urllib.parse.unquote(url.password or ""),
        "HOST": url.hostname, "PORT": str(url.port or 5432)}}
    settings.ALLOWED_HOSTS = ["api.example.com", "rmm.example.com", "testserver", "127.0.0.1"]
    idp = FakeIdP()
    settings.CHECK_TOKEN_URL = idp.base + "/api/v2/checktoken"
    import django

    django.setup()
    from django.apps import apps
    from django.core.cache import cache
    from django.db import connection
    from django.test import Client as DjangoClient
    from rest_framework.test import APIClient
    from accounts.models import Role, User
    from allauth.account.models import EmailAddress
    from allauth.socialaccount.models import SocialAccount, SocialApp
    from core.models import CodeSignToken, CoreSettings
    from django.contrib.auth.hashers import is_password_usable
    from knox.models import AuthToken
    from logs.models import AuditLog
    from tacticalrmm.middleware import request_local

    schema = "go_sso_" + uuid.uuid4().hex
    tokens = {i: hashlib.sha256(f"sso-user-{i}".encode()).hexdigest() for i in (1, 2, 3)}
    fixed = datetime(2024, 1, 2, 3, 4, 5, tzinfo=timezone.utc)
    failures = []

    def seed(app_settings=None, sso_enabled=True, code_sign="valid-token"):
        request_local.username = None
        request_local.debug_info = {}
        cache.clear()
        for model in (AuditLog, AuthToken, SocialAccount, EmailAddress, SocialApp, CodeSignToken):
            model.objects.all().delete()
        User.objects.all().delete()
        Role.objects.all().delete()
        CoreSettings.objects.all().delete()
        with connection.cursor() as cursor:
            cursor.execute("DELETE FROM go_mesh_sync")
            cursor.execute("DELETE FROM django_session")
            for table in ("socialaccount_socialapp", "socialaccount_socialaccount", "accounts_user", "account_emailaddress"):
                cursor.execute(f"SELECT setval(pg_get_serial_sequence('{table}', 'id'), 100, true)")
        CoreSettings.objects.bulk_create([CoreSettings(id=1, sso_enabled=sso_enabled, smtp_host_password="smtp-secret")])
        if code_sign:
            CodeSignToken.objects.bulk_create([CodeSignToken(id=1, token=code_sign)])
        Role.objects.bulk_create([Role(id=1, name="Reader", can_list_accounts=True), Role(id=2, name="SSO role")])
        User.objects.bulk_create([
            User(id=1, username="admin", is_superuser=True, email="admin@example.com"),
            User(id=2, username="reader", role_id=1),
            User(id=3, username="alice", email="alice@example.com"),
            User(id=4, username="sleeper", is_active=False, email="sleeper@example.com"),
            User(id=5, username="blocked", block_dashboard_login=True),
        ])
        for user in User.objects.all():
            user.set_password("local-password")
            user.save(update_fields=["password"])
        User.objects.update(created_time=fixed, modified_time=fixed, date_joined=fixed, totp_key="JBSWY3DPEHPK3PXP")
        AuthToken.objects.bulk_create([AuthToken(digest=hashlib.sha512(bytes.fromhex(t)).hexdigest(), token_key=t[:8],
                                                 user_id=i, expiry=datetime(2099, 1, 1, tzinfo=timezone.utc)) for i, t in tokens.items()])
        SocialApp.objects.create(id=10, name="Corp IdP", provider="openid_connect", provider_id="Corp-IdP",
                                 client_id="client", secret="s3cret",
                                 settings=app_settings or {"server_url": idp.base, "role": 2})
        SocialApp.objects.create(id=11, name="Another", provider="openid_connect", provider_id="Another",
                                 client_id="c2", secret="", settings={"server_url": "https://login.microsoftonline.com/x", "role": None})
        SocialAccount.objects.create(user_id=5, provider="Corp-IdP", uid="blocked-uid")
        SocialAccount.objects.create(user_id=4, provider="Corp-IdP", uid="sleeper-uid")
        SocialAccount.objects.create(user_id=2, provider="Corp-IdP", uid="reader-uid", extra_data={"old": True})

    def state(redact_secret=True):
        def rows(qs, drop=()):
            out = []
            for row in qs:
                for key in drop:
                    row.pop(key, None)
                out.append(row)
            return out
        users = []
        for user in User.objects.order_by("id").values():
            user["password"] = "usable" if is_password_usable(user["password"]) else "unusable"
            for key in ("created_time", "modified_time", "date_joined", "last_login"):
                user[key] = user[key] if user[key] in (None, fixed) else "timestamp"
            if user["totp_key"] != "JBSWY3DPEHPK3PXP":
                assert re.fullmatch(r"[A-Z2-7]{32}", user["totp_key"] or ""), user["totp_key"]
                user["totp_key"] = "random"
            users.append(user)
        audits = []
        for entry in AuditLog.objects.order_by("id").values():
            del entry["id"]
            entry["entry_time"] = "timestamp"
            for key in ("before_value", "after_value"):
                if isinstance(entry[key], dict):
                    entry[key] = {k: "timestamp" if k in ("created_time", "modified_time") and v else "[redacted]" if k in {"smtp_host_password", "mesh_token", "twilio_auth_token", "twilio_account_sid", "open_ai_token", "minimax_token"} and v else v
                                  for k, v in entry[key].items()}
            if isinstance(entry["debug_info"], dict) and "at" in entry["debug_info"]:
                entry["debug_info"]["at"] = "timestamp"
            audits.append(entry)
        apps_ = rows(SocialApp.objects.order_by("id").values())
        if redact_secret:
            for app in apps_:
                app["secret"] = "set" if app["secret"] else ""
        return {
            "users": users, "audit": audits, "apps": apps_,
            "emails": rows(EmailAddress.objects.order_by("user_id", "email").values(), drop=("id",)),
            "social": rows(SocialAccount.objects.order_by("provider", "uid").values(), drop=("id", "last_login", "date_joined")),
            "core": list(CoreSettings.objects.values("sso_enabled", "block_local_user_logon")),
            "tokens": sorted(AuthToken.objects.values_list("user_id", flat=True)),
        }

    def diff(a, b, path=""):
        if isinstance(a, dict) and isinstance(b, dict):
            return [d for k in sorted(set(a) | set(b), key=str) for d in diff(a.get(k, "<absent>"), b.get(k, "<absent>"), f"{path}.{k}")]
        if isinstance(a, (list, tuple)) and isinstance(b, (list, tuple)) and len(a) == len(b):
            return [d for i, (x, y) in enumerate(zip(a, b)) for d in diff(x, y, f"{path}[{i}]")]
        if isinstance(a, list) and isinstance(b, list):
            return [f"{path}: django has {len(a)} entries, go has {len(b)}: django={str(a)[:300]} go={str(b)[:300]}"]
        return [] if a == b else [f"{path or '.'}: django={a!r} go={b!r}"]

    def compare(name, django_value, go_value):
        problems = diff(django_value, go_value)
        if problems:
            failures.append(name)
            print(f"MISMATCH {name}")
            for line in problems[:12]:
                print("   ", line[:400])

    try:
        with connection.cursor() as cursor:
            cursor.execute(f'CREATE SCHEMA "{schema}"')
            cursor.execute(f'SET search_path TO "{schema}"')
        with connection.schema_editor() as editor:
            for model in apps.get_models():
                if model._meta.managed and not model._meta.proxy:
                    editor.create_model(model)
        with connection.cursor() as cursor:
            cursor.execute((Path(__file__).resolve().parents[1] / "migrations/001_mesh_sync.sql").read_text())
        with socket.socket() as listener:
            listener.bind(("127.0.0.1", 0))
            port = listener.getsockname()[1]
        env = os.environ | {
            "DATABASE_URL": args.dsn + "?" + urllib.parse.urlencode({"search_path": schema}),
            "LISTEN_ADDR": f"127.0.0.1:{port}", "CORS_ALLOWED_ORIGINS": ORIGIN,
            "DJANGO_SECRET_KEY": settings.SECRET_KEY, "SESSION_COOKIE_DOMAIN": settings.SESSION_COOKIE_DOMAIN,
            "REDIS_URL": args.redis_url, "LOGIN_THROTTLE_PREFIX": schema + ":",
            "SSO_API_BASE_URL": API, "AGENT_API_URL": API, "AGENT_BASE_URL": idp.base,
        }
        process = subprocess.Popen([str(binary)], env=env, stdout=subprocess.DEVNULL)
        base = f"http://127.0.0.1:{port}"
        for _ in range(100):
            try:
                with urllib.request.urlopen(base + "/", timeout=1):
                    break
            except OSError:
                time.sleep(0.05)
        else:
            raise RuntimeError("Go API did not become ready")

        class NoRedirect(urllib.request.HTTPRedirectHandler):
            def redirect_request(self, *args, **kwargs):
                return None
        opener = urllib.request.build_opener(NoRedirect)

        def go(method, path, data=None, user=None, headers=None, form=None):
            headers = dict(headers or {})
            body = None
            if user:
                headers["Authorization"] = "Token " + tokens[user]
            if data is not None:
                headers["Content-Type"] = "application/json"
                body = json.dumps(data).encode()
            if form is not None:
                headers["Content-Type"] = "application/x-www-form-urlencoded"
                body = urllib.parse.urlencode(form).encode()
            try:
                response = opener.open(urllib.request.Request(base + path, method=method, headers=headers, data=body), timeout=30)
            except urllib.error.HTTPError as error:
                response = error
            with response:
                raw = response.read()
                cookies = http.cookies.SimpleCookie()
                for header in response.headers.get_all("Set-Cookie") or []:
                    cookies.load(header)
                try:
                    payload = json.loads(raw) if raw else None
                except ValueError:
                    payload = raw.decode(errors="replace")
                return response.status, payload, response.headers.get("Location"), {k: v.value for k, v in cookies.items()}

        def django(method, path, data=None, user=None):
            client = APIClient()
            if user:
                client.credentials(HTTP_AUTHORIZATION="Token " + tokens[user])
            kwargs = {} if data is None else {"data": json.dumps(data), "content_type": "application/json"}
            response = client.generic(method, path, **kwargs)
            return response.status_code, json.loads(response.content) if response.content else None

        # ---- provider CRUD, settings, disconnect -------------------------------------------
        P, S, A = "/accounts/ssoproviders/", "/accounts/ssoproviders/settings/", "/accounts/ssoproviders/account/"
        good = {"name": " New  IdP! ", "client_id": "cid", "secret": "sec", "server_url": "https://idp.example.org", "role": 2}
        cases = [
            (2, "GET", P, None), (3, "GET", P, None), (1, "GET", P, None), (2, "POST", P, good),
            (1, "POST", P, good), (1, "POST", P, {**good, "role": 0, "secret": ""}),
            (1, "POST", P, {**good, "name": "x" * 41}), (1, "POST", P, {**good, "name": ""}),
            (1, "POST", P, {k: v for k, v in good.items() if k != "client_id"}),
            (1, "POST", P, {k: v for k, v in good.items() if k != "secret"}),
            (1, "PUT", P + "10/", {"client_id": "new", "secret": "rotated", "server_url": idp.base, "role": None}),
            (1, "PUT", P + "10/", {"server_url": "https://other", "role": 1}),
            (1, "PUT", P + "10/", {"client_id": "", "server_url": "x", "role": 1}),
            (1, "PUT", P + "999/", {"server_url": "x", "role": 1}), (2, "PUT", P + "10/", {"server_url": "x", "role": 1}),
            (1, "DELETE", P + "11/", None), (1, "DELETE", P + "999/", None), (2, "DELETE", P + "10/", None),
            (2, "GET", S, None), (3, "GET", S, None),
            (1, "POST", S, {"block_local_user_logon": True, "sso_enabled": True}),
            (1, "POST", S, {"block_local_user_logon": True, "sso_enabled": False}),
            (1, "POST", S, {"block_local_user_logon": "yes", "sso_enabled": True}),
            (2, "POST", S, {"block_local_user_logon": False, "sso_enabled": False}),
            (1, "DELETE", A, {"provider": "Corp-IdP", "account": "reader-uid"}),
            (1, "DELETE", A, {"provider": "Corp-IdP", "account": "missing"}),
            (2, "DELETE", A, {"provider": "Corp-IdP", "account": "reader-uid"}),
        ]
        for user, method, path, body in cases:
            seed()
            d_status, d_body = django(method, path, body, user)
            d_state = state()
            seed()
            g_status, g_body, _, _ = go(method, path, body, user)
            g_state = state()
            if body and "yes" in body.values():
                # Django audits before BooleanField rejects "yes" (423, nothing
                # saved); Go rejects first and writes no misleading audit entry.
                assert d_status == g_status == 423 and len(d_state["audit"]) == 1 and not g_state["audit"]
                d_state["audit"] = []
            if isinstance(d_body, list):  # Go masks client secrets
                for row in d_body:
                    row["secret"] = MASK if row.get("secret") else ""
            compare(f"{method} {path} as {user}: response", (d_status, d_body), (g_status, g_body))
            compare(f"{method} {path} {body} as {user}: state", d_state, g_state)
        # SSO enabling without a valid sponsorship token is refused (423) by both.
        for code_sign in ("bad-token", None):
            seed(sso_enabled=False, code_sign=code_sign)
            d = django("POST", S, {"block_local_user_logon": False, "sso_enabled": True}, 1), state()
            seed(sso_enabled=False, code_sign=code_sign)
            g = go("POST", S, {"block_local_user_logon": False, "sso_enabled": True}, 1)[:2], state()
            compare(f"enable SSO with code-sign {code_sign}", d, g)
        # A masked secret sent back by the edit form keeps the stored secret (Go-only).
        seed()
        go("PUT", P + "10/", {"client_id": "client", "secret": MASK, "server_url": idp.base, "role": 2}, 1)
        compare("masked secret keeps stored secret", "s3cret", SocialApp.objects.get(pk=10).secret)

        # ---- config ------------------------------------------------------------------------
        seed()
        d_config = json.loads(DjangoClient().get("/_allauth/browser/v1/config/").content)
        compare("config", d_config, go("GET", "/_allauth/browser/v1/config/")[1])
        seed(sso_enabled=False)
        compare("config disabled", json.loads(DjangoClient().get("/_allauth/browser/v1/config/").content),
                go("GET", "/_allauth/browser/v1/config/")[1])

        # ---- OIDC login flow ---------------------------------------------------------------
        def django_login(claims):
            client = DjangoClient()
            client.get("/_allauth/browser/v1/config/")
            with patch("ee.sso.adapter.sync_mesh_perms_task.delay"):
                response = client.post("/_allauth/browser/v1/auth/provider/redirect/",
                                       {"provider": "Corp-IdP", "process": "login", "callback_url": CALLBACK},
                                       secure=True, HTTP_HOST="api.example.com")
                assert response.status_code == 302, response.status_code
                params, code = idp.authorize(response["Location"], claims)
                assert params["redirect_uri"] == API + "/accounts/oidc/Corp-IdP/login/callback/", params
                response = client.get("/accounts/oidc/Corp-IdP/login/callback/", {"code": code, "state": params["state"]},
                                      secure=True, HTTP_HOST="api.example.com")
            location = response["Location"]
            response = client.post("/accounts/ssoproviders/token/", secure=True, HTTP_HOST="api.example.com")
            return location, response.status_code, json.loads(response.content)

        def go_login(claims):
            jar = go("GET", "/_allauth/browser/v1/config/")[3]
            headers = {"Origin": ORIGIN, "Cookie": f"csrftoken={jar['csrftoken']}"}
            status, _, location, cookies = go("POST", "/_allauth/browser/v1/auth/provider/redirect/", headers=headers,
                                              form={"provider": "Corp-IdP", "process": "login", "callback_url": CALLBACK,
                                                    "csrfmiddlewaretoken": jar["csrftoken"]})
            assert status == 302, (status, location)
            params, code = idp.authorize(location, claims)
            assert params["redirect_uri"] == API + "/accounts/oidc/Corp-IdP/login/callback/", params
            assert params.get("nonce"), "nonce missing"
            query = urllib.parse.urlencode({"code": code, "state": params["state"]})
            status, _, location, cookies = go("GET", f"/accounts/oidc/Corp-IdP/login/callback/?{query}",
                                              headers={"Cookie": f"sessionid={cookies['sessionid']}"})
            assert status == 302, status
            session = cookies.get("sessionid", "")
            status, body, _, _ = go("POST", "/accounts/ssoproviders/token/", headers={
                "Origin": ORIGIN, "X-CSRFToken": jar["csrftoken"],
                "Cookie": f"csrftoken={jar['csrftoken']}; sessionid={session}"})
            return location, status, body

        def outcome(result):
            location, status, body = result
            error = dict(urllib.parse.parse_qsl(urllib.parse.urlsplit(location).query)).get("error")
            if isinstance(body, dict) and "token" in body:
                assert re.fullmatch(r"[0-9a-f]{64}", body["token"]), body
                body = {**body, "token": "token", "expiry": "expiry"}
            return error, status, body

        base_claims = {"email_verified": True, "given_name": "New", "family_name": "User", "name": "New User"}
        flows = {
            "signup": ({"sub": "new-uid", "email": "New@Example.com", "preferred_username": "alice"}, {"signup": True}),
            "signup without email": ({"sub": "anon", "preferred_username": "fresh"}, {"signup": True}),
            "linked account": ({"sub": "reader-uid", "email": "r@example.com"}, {}),
            "verified email connects": ({"sub": "admin-uid", "email": "admin@example.com"}, {}),
            "unverified email collision": ({"sub": "evil", "email": "admin@example.com", "email_verified": False}, {"go_error": "unknown"}),
            "inactive linked user": ({"sub": "sleeper-uid"}, {}),
            "license invalid": ({"sub": "x-uid", "email": "x@example.com"}, {"code_sign": "bad-token"}),
            "role missing": ({"sub": "y-uid", "email": "y@example.com"}, {"signup": True, "settings": {"server_url": idp.base, "role": 999}}),
            "blocked dashboard user": ({"sub": "blocked-uid"}, {"go_only": True}),
        }
        for name, (claims, options) in flows.items():
            claims = {**base_claims, **claims}
            seed(app_settings=options.get("settings"), code_sign=options.get("code_sign", "valid-token"))
            d_result = outcome(django_login(claims))
            if options.get("signup"):
                # allauth records no authentication method for a social signup, so
                # Django's token exchange fails until a second login; Go issues
                # the token at once. Compare against Django's second login.
                compare(f"flow {name}: django first login", (None, 403, "No pending login session found"), d_result)
                d_result = outcome(django_login(claims))
            d_state = state()
            seed(app_settings=options.get("settings"), code_sign=options.get("code_sign", "valid-token"))
            g_result, g_state = outcome(go_login(claims)), state()
            if options.get("go_only"):
                compare(f"flow {name}: Go refuses", (403, "No pending login session found"), g_result[1:])
                continue
            if "go_error" in options:  # allauth: pending signup form; Go: explicit rejection
                d_result = (options["go_error"],) + d_result[1:]
            compare(f"flow {name}: outcome", d_result, g_result)
            if options.get("signup"):
                # TacticalSocialAdapter looks the app up by str(provider) (its
                # name), so Django only applies the role when name == provider_id.
                new = [u for u in g_state["users"] if u["id"] > 100]
                expected = 2 if not options.get("settings") else None
                compare(f"flow {name}: go applies provider role", [expected], [u["role_id"] for u in new])
                for user in d_state["users"] + g_state["users"]:
                    if user["id"] > 100:
                        user["role_id"] = "provider role"
            compare(f"flow {name}: state", d_state, g_state)
        # Replaying a used state / forged state fails closed on Go.
        seed()
        status, _, location, _ = go("GET", "/accounts/oidc/Corp-IdP/login/callback/?code=x&state=forged")
        compare("forged state", (302, "unknown"), (status, dict(urllib.parse.parse_qsl(urllib.parse.urlsplit(location).query)).get("error")))
        # CSRF: a foreign Origin cannot start a login.
        jar = go("GET", "/_allauth/browser/v1/config/")[3]
        status = go("POST", "/_allauth/browser/v1/auth/provider/redirect/", headers={"Origin": "https://evil.example", "Cookie": f"csrftoken={jar['csrftoken']}"},
                    form={"provider": "Corp-IdP", "process": "login", "callback_url": CALLBACK, "csrfmiddlewaretoken": jar["csrftoken"]})[0]
        compare("csrf foreign origin", 403, status)
        status, _, location, _ = go("POST", "/_allauth/browser/v1/auth/provider/redirect/", headers={"Origin": ORIGIN, "Cookie": f"csrftoken={jar['csrftoken']}"},
                                    form={"provider": "Corp-IdP", "process": "login", "callback_url": "https://evil.example/cb", "csrfmiddlewaretoken": jar["csrftoken"]})
        compare("foreign callback_url", (302, True), (status, location.startswith(CALLBACK + "?error=unknown")))
    finally:
        if "process" in locals():
            process.terminate()
            process.wait(timeout=10)
        with connection.cursor() as cursor:
            cursor.execute(f'DROP SCHEMA IF EXISTS "{schema}" CASCADE')
        idp.server.shutdown()
    if failures:
        print(f"{len(failures)} SSO contract mismatches")
        sys.exit(1)
    print("SSO contracts match")


if __name__ == "__main__":
    main()
