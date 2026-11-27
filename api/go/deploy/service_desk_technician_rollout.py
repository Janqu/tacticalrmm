"""Scoped technician release; additive migration, guarded activation and rollback."""
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import subprocess
import sys
import time
import urllib.error
import urllib.request

RELEASE = "qdt-service-desk-technician-20261117"
STAGE = Path("/var/tmp") / RELEASE
BACKUP = Path("/var/backups") / RELEASE
FRONT = Path("/etc/nginx/sites-enabled/frontend.conf")
BINARY = Path("/opt/rmm-go-trial/service-desk-api")
OLD_ROOT = "/var/www/rmm/releases/qdt-live-status-20261106"
OLD_BINARY = "3fb51565e81d4da2a6fc0e1a3102691677058d7bfb38c78eea9fc9ff673c91d3"
SERVICE = "rmm-service-desk.service"


def digest(path):
    return hashlib.sha256(Path(path).read_bytes()).hexdigest()


def run(args, **kwargs):
    return subprocess.run(args, check=True, **kwargs)


def sql(statement):
    return subprocess.check_output(
        ["runuser", "-u", "postgres", "--", "psql", "-X", "-q", "-A", "-t", "-v", "ON_ERROR_STOP=1", "-d", "tacticalrmm"],
        input=statement, text=True,
    ).strip()


def literal(value):
    return "'" + str(value).replace("'", "''") + "'"


def pid(service):
    return subprocess.check_output(["systemctl", "show", service, "-p", "MainPID", "--value"], text=True).strip()


def state():
    return json.loads((BACKUP / "state.json").read_text())


def save(value):
    (BACKUP / "state.json").write_text(json.dumps(value, indent=2))


def manifest():
    for name, want in json.loads((STAGE / "manifest.json").read_text()).items():
        path = STAGE / name
        assert path.is_relative_to(STAGE) and ".." not in Path(name).parts
        assert digest(path) == want, name


def stable(value):
    for path, want in value["stable_hashes"].items():
        assert digest(path) == want, path
    for service, want in value["main_pids"].items():
        assert pid(service) == want, service


def request(url, method="GET", body=None, headers=None, expect=200):
    data = None if body is None else json.dumps(body).encode()
    req = urllib.request.Request(url, data=data, method=method, headers=headers or {})
    try:
        with urllib.request.urlopen(req, timeout=30) as response:
            code, payload = response.status, response.read()
    except urllib.error.HTTPError as error:
        code, payload = error.code, error.read()
    assert code == expect, f"{method} {url}: HTTP {code}, expected {expect}"
    return payload


def replace_file(source, target):
    target = Path(target)
    temporary = target.with_name(target.name + ".technician-new")
    shutil.copy2(source, temporary)
    os.replace(temporary, target)


def prepare():
    assert os.geteuid() == 0 and not BACKUP.exists()
    manifest()
    roots = set(re.findall(r"root\s+([^;]+);", FRONT.read_text()))
    assert roots == {OLD_ROOT}, roots
    assert digest(BINARY) == OLD_BINARY
    assert sql("SELECT count(*) FROM clients_site s JOIN clients_client c ON c.id=s.client_id WHERE s.id=63 AND s.name='Clients' AND c.id=36 AND c.name='#Test-QDT';") == "1"
    assert sql("SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND table_name='go_service_comment' AND column_name='minutes';") == "0"
    BACKUP.mkdir(mode=0o700)
    shutil.copy2(FRONT, BACKUP / "frontend.conf")
    shutil.copy2(BINARY, BACKUP / "service-desk-api")
    old = Path(OLD_ROOT)
    prior = json.loads(Path("/var/backups/qdt-service-desk-20261030-account-views/state.json").read_text())
    paths = set(prior["stable_hashes"])
    paths.update(str(p) for p in Path("/etc/nginx/sites-enabled").iterdir() if p != FRONT)
    paths.update(str(p) for p in Path("/opt/rmm-go-trial").iterdir() if p.is_file() and os.access(p, os.X_OK) and p != BINARY)
    services = subprocess.check_output(["systemctl", "list-units", "--type=service", "--state=running", "--no-legend", "--plain"], text=True)
    protected = [line.split()[0] for line in services.splitlines() if re.match(r"(?:rmm-|qdt-rmm-)", line.lstrip()) and line.split()[0] != SERVICE]
    assert {"rmm-go-trial.service", "rmm-go-installer.service", "rmm-go-live-status.service"}.issubset(protected)
    value = {
        "previous_webroot": OLD_ROOT,
        "webroot": str(old.parent / RELEASE),
        "old_binary_hash": digest(BINARY),
        "new_binary_hash": digest(STAGE / "service-desk-api"),
        "old_front_hash": digest(FRONT),
        "old_entry_hash": digest(old / "service-desk/index.html"),
        "stable_hashes": {p: digest(p) for p in sorted(paths)},
        "main_pids": {service: pid(service) for service in protected},
        "base_hashes": {str(p.relative_to(old)): digest(p) for p in old.rglob("*") if p.is_file() and p != old / "service-desk/index.html"},
    }
    assert all(p != "0" for p in value["main_pids"].values())
    save(value)
    with (BACKUP / "service-desk.dump").open("wb") as output:
        run(["runuser", "-u", "postgres", "--", "pg_dump", "-Fc", "--no-owner", "--no-acl", "-t", "public.go_service_*", "-d", "tacticalrmm"], stdout=output)
    os.chmod(BACKUP / "service-desk.dump", 0o600)
    run(["pg_restore", "--list", str(BACKUP / "service-desk.dump")], stdout=subprocess.DEVNULL)
    (BACKUP / "BACKUP_READY").touch()
    print("BACKUP_READY; source webroot, binary and unrelated services captured")


def rollback():
    value = state()
    assert digest(FRONT) in (value["old_front_hash"], value.get("new_front_hash"))
    assert digest(BINARY) in (value["old_binary_hash"], value["new_binary_hash"])
    replace_file(BACKUP / "service-desk-api", BINARY)
    run(["systemctl", "restart", SERVICE])
    replace_file(BACKUP / "frontend.conf", FRONT)
    run(["nginx", "-t"])
    run(["systemctl", "reload", "nginx"])
    (BACKUP / "ROLLED_BACK").touch()
    print("ROLLED_BACK; additive columns and new ticket data retained")


def activate():
    assert (BACKUP / "BACKUP_READY").exists() and not (BACKUP / "ACTIVATED").exists()
    manifest()
    value = state()
    stable(value)
    assert digest(FRONT) == value["old_front_hash"] and digest(BINARY) == value["old_binary_hash"]
    old, web = Path(value["previous_webroot"]), Path(value["webroot"])
    assert not web.exists()
    shutil.copytree(old, web, symlinks=True, copy_function=os.link)
    # Atomic replacement keeps the hard-linked previous entry intact.
    replace_file(STAGE / "web/service-desk/index.html", web / "service-desk/index.html")
    for asset in (STAGE / "web/assets").iterdir():
        target = web / "service-desk/assets" / asset.name
        if target.exists():
            assert digest(target) == digest(asset), "existing asset collision"
        else:
            shutil.copy2(asset, target)
    for name, want in value["base_hashes"].items():
        assert digest(web / name) == want, name
    assert (web / "service-desk/env-config.js").is_file() and (web / "service-desk/theme-init.js").is_file()
    new = (BACKUP / "frontend.conf").read_text().replace(str(old), str(web))
    value["new_front_hash"] = hashlib.sha256(new.encode()).hexdigest()
    save(value)
    run(["systemd-run", "--quiet", "--unit=" + RELEASE + "-rollback", "--on-active=15m", "/usr/bin/python3", str(STAGE / "rollout.py"), "rollback"])
    try:
        sql("BEGIN; SET LOCAL lock_timeout='5s'; SET LOCAL statement_timeout='60s';\n" + (STAGE / "068_service_desk_work_time.sql").read_text() + "\nCOMMIT;")
        replace_file(STAGE / "service-desk-api", BINARY)
        os.chmod(BINARY, 0o755)
        run(["systemctl", "restart", SERVICE])
        for attempt in range(40):
            try:
                assert json.loads(request("http://127.0.0.1:18085/health/"))["status"] == "ok"
                break
            except (OSError, AssertionError):
                time.sleep(.25)
        else:
            raise RuntimeError("service-desk health failed")
        candidate = BACKUP / "new-frontend.conf"
        candidate.write_text(new)
        replace_file(candidate, FRONT)
        run(["nginx", "-t"])
        run(["systemctl", "reload", "nginx"])
        stable(value)
        (BACKUP / "ACTIVATED").touch()
        print("ACTIVATED; rollback timer armed")
    except BaseException:
        rollback()
        run(["systemctl", "stop", RELEASE + "-rollback.timer"])
        raise


def authenticated_smoke():
    raw = secrets.token_bytes(32)
    token, hashed = raw.hex(), hashlib.sha512(raw).hexdigest()
    title = "[Deploytest Techniker 20261117] " + secrets.token_hex(8)
    assert sql("SELECT count(*) FROM accounts_user WHERE id=29 AND username='jqueisser' AND is_active AND NOT is_installer_user AND agent_id IS NULL;") == "1"
    headers = {"Authorization": "Token " + token, "Content-Type": "application/json", "Origin": "https://rmm.q-dt.de"}
    base = "https://api.q-dt.de/service_desk/tickets/"
    try:
        sql("INSERT INTO knox_authtoken(digest,token_key,user_id,created,expiry) VALUES(" + literal(hashed) + "," + literal(token[:8]) + ",29,now(),now()+interval '10 minutes');")
        options = json.loads(request("https://api.q-dt.de/service_desk/options/", headers=headers))
        assert options["can_manage"] and any(site["id"] == 63 for site in options["sites"])
        created = json.loads(request(base, method="POST", headers=headers, body={"site_id": 63, "title": title, "body": "Temporäre interne Release-Abnahme; keine Kundennachricht.", "status": "open", "priority": "normal", "portal_visible": False}, expect=201))
        assert created["site_id"] == 63 and created["author"] == "jqueisser" and not created["portal_visible"] and created["requester_id"] is None
        url = base + str(created["id"]) + "/"
        payload = {"body": "Standardantwort und Druckdienst-Prüfung: temporäre Release-Abnahme.", "minutes": 15, "status": "closed", "expected_version": created["version"], "public": False}
        note = json.loads(request(url + "comments/", method="POST", headers=headers, body=payload, expect=201))
        assert note["minutes"] == 15 and not note["public"]
        request(url + "comments/", method="POST", headers=headers, body=payload, expect=409)
        detail = json.loads(request(url, headers=headers))
        assert detail["record"]["status"] == "closed" and detail["record"]["version"] == created["version"] + 1
        assert detail["total_minutes"] == 15 and len(detail["comments"]) == 1 and detail["comments"][0]["minutes"] == 15
        assert "comments_has_more" in detail
        older = json.loads(request(url + "?comments_before=" + str(note["id"]), headers=headers))
        assert older["comments"] == [] and not older["comments_has_more"]
        assert sql("SELECT (SELECT count(*) FROM go_service_outbound WHERE record_id=" + str(created["id"]) + ")+(SELECT count(*) FROM go_service_channel_reply WHERE record_id=" + str(created["id"]) + ");") == "0"
        return {"authenticated_api": True, "atomic_time_note_status": True, "stale_write_rejected": True, "single_time_booking": True, "history_cursor": True, "customer_messages_sent": False, "site_id": 63}
    finally:
        sql("BEGIN; DELETE FROM go_service_record WHERE kind='tickets' AND site_id=63 AND author='jqueisser' AND title=" + literal(title) + " AND NOT portal_visible AND requester_id IS NULL; DELETE FROM knox_authtoken WHERE digest=" + literal(hashed) + "; COMMIT;")
        assert sql("SELECT count(*) FROM go_service_record WHERE title=" + literal(title) + ";") == "0"
        assert sql("SELECT count(*) FROM knox_authtoken WHERE digest=" + literal(hashed) + ";") == "0"


def verify():
    assert (BACKUP / "ACTIVATED").exists()
    value = state()
    stable(value)
    manifest()
    assert digest(BINARY) == value["new_binary_hash"] and digest(FRONT) == value["new_front_hash"]
    assert digest(Path(OLD_ROOT) / "service-desk/index.html") == value["old_entry_hash"]
    web = Path(value["webroot"])
    for name, want in value["base_hashes"].items():
        assert digest(web / name) == want, name
    for route in ("tickets", "tickets/settings"):
        assert request("https://rmm.q-dt.de/" + route) == (STAGE / "web/service-desk/index.html").read_bytes()
    assert request("https://rmm.q-dt.de/documentation") == (Path(OLD_ROOT) / "service-desk/word-index.html").read_bytes()
    for asset in (STAGE / "web/assets").iterdir():
        assert request("https://rmm.q-dt.de/service-desk/assets/" + asset.name) == asset.read_bytes()
    request("https://api.q-dt.de/service_desk/tickets/", expect=401)
    request("https://api.q-dt.de/service_desk/tickets/1/comments/", method="POST", body={}, expect=401)
    request("http://127.0.0.1:18085/agents/", expect=404)
    request("https://portal.q-dt.de/service_desk/saved-views/", expect=404)
    proof = authenticated_smoke()
    proof["unrelated_files_and_processes_preserved"] = True
    proof["temporary_ticket_and_token_removed"] = True
    (BACKUP / "acceptance.json").write_text(json.dumps(proof, indent=2))
    stable(value)
    run(["systemctl", "stop", RELEASE + "-rollback.timer"])
    (BACKUP / "VERIFIED").touch()
    print("VERIFIED; public assets, authenticated quick work, conflict handling and cleanup passed; rollback timer stopped")


if __name__ == "__main__":
    {"prepare": prepare, "activate": activate, "verify": verify, "rollback": rollback}[sys.argv[1]]()
