"""Scoped UI/inbox release. Run from the verified staged package on the RMM host."""
import hashlib
import json
import os
import pathlib
import platform
import re
import shutil
import subprocess
import sys
import time
import urllib.error
import urllib.request

RELEASE = "qdt-service-desk-20261029-inboxes"
STAGE = pathlib.Path("/var/tmp") / RELEASE
BACKUP = pathlib.Path("/var/backups") / RELEASE
FRONT = pathlib.Path("/etc/nginx/sites-enabled/frontend.conf")
BINARY = pathlib.Path("/opt/rmm-go-trial/service-desk-api")
SETTINGS = pathlib.Path("/var/lib/qdt-rmm/service-desk/service-desk.json")
LAYOUT = "patch17-DeijcRF6.js"
LAYOUT_SHA = "c255347d661883d57ece7985d6463e102d0af208b182b86193b202443e78a270"
NAV_NEEDLE = 'o("nav",vo,['


def navigation_patch(source):
    # Preserve the frozen production application; only add ordinary navigation links.
    # Source equivalent: RmmNavigation.vue, normal RMM mode (full-page support links).
    if source.count(NAV_NEEDLE) != 1:
        raise RuntimeError("production navigation differs; refusing patch")
    def icon(paths):
        children = ','.join('o("path",{d:' + json.dumps(path) + '})' for path in paths)
        return 'o("svg",{xmlns:"http://www.w3.org/2000/svg",width:16,height:16,viewBox:"0 0 24 24",fill:"none",stroke:"currentColor","stroke-width":2,"stroke-linecap":"round","stroke-linejoin":"round","aria-hidden":"true"},[' + children + '])'
    ticket = icon(["M2 9a3 3 0 0 1 0 6v3a1 1 0 0 0 1 1h18a1 1 0 0 0 1-1v-3a3 3 0 0 1 0-6V6a1 1 0 0 0-1-1H3a1 1 0 0 0-1 1Z", "M13 5v2m0 4v2m0 4v2"])
    book = icon(["M12 7v14", "M3 3h5a4 4 0 0 1 4 4 4 4 0 0 1 4-4h5v17h-5a4 4 0 0 0-4 1 4 4 0 0 0-4-1H3Z"])
    links = 'o("a",{href:"/tickets",class:"qdt-nav-link"},[' + ticket + ',m("Tickets")]),o("a",{href:"/documentation",class:"qdt-nav-link"},[' + book + ',m("Dokumentation")]),'
    # Put support after the existing device link, matching the source navigation order.
    dashboard = 'r[20]||(r[20]=m("Geräte",-1))]),_:1}),'
    if source.count(dashboard) != 1:
        raise RuntimeError("production device link differs; refusing patch")
    return source.replace(dashboard, dashboard + links, 1)


def run(args, **kwargs):
    return subprocess.run(args, check=True, **kwargs)


def digest(path):
    return hashlib.sha256(pathlib.Path(path).read_bytes()).hexdigest()


def pid(service):
    return subprocess.check_output(["systemctl", "show", service, "-p", "MainPID", "--value"], text=True).strip()


def save(state):
    tmp = BACKUP / "state.json.new"
    tmp.write_text(json.dumps(state, indent=2))
    os.replace(tmp, BACKUP / "state.json")


def state():
    return json.loads((BACKUP / "state.json").read_text())


def stable(s):
    for path, want in s["stable_hashes"].items():
        assert digest(path) == want, "unrelated file changed: " + path
    for service, want in s["main_pids"].items():
        assert pid(service) == want, "unrelated service restarted: " + service


def get(url, want=200, method="GET"):
    request = urllib.request.Request(url, method=method, data=b"{}" if method == "POST" else None)
    try:
        response = urllib.request.urlopen(request, timeout=15)
    except urllib.error.HTTPError as error:
        response = error
    body = response.read()
    assert response.status == want, (url, response.status, want)
    return body


def prepare():
    assert os.geteuid() == 0 and platform.machine() == "x86_64"
    assert not BACKUP.exists()
    manifest = json.loads((STAGE / "manifest.json").read_text())
    for rel, want in manifest.items():
        assert digest(STAGE / rel) == want, rel
    roots = set(re.findall(r"root\s+([^;]+);", FRONT.read_text()))
    assert len(roots) == 1
    old = pathlib.Path(next(iter(roots)))
    assert old.name == "qdt-service-desk-20261029-templates"
    assert digest(old / LAYOUT) == LAYOUT_SHA
    navigation_patch((old / LAYOUT).read_text())
    assert not list(old.glob(LAYOUT + ".*")), "compressed layout needs separate review"
    BACKUP.mkdir(mode=0o700)
    for source, name in [(FRONT, "frontend.conf"), (BINARY, "service-desk-api"), (SETTINGS, "service-desk.json")]:
        shutil.copy2(source, BACKUP / name)
    os.chmod(BACKUP / "service-desk.json", 0o600)
    prior = json.loads(pathlib.Path("/var/backups/qdt-service-desk-20261029-templates/state.json").read_text())
    s = {"previous_webroot": str(old), "webroot": str(old.parent / RELEASE), "old_front_hash": digest(FRONT), "old_binary_hash": digest(BINARY), "new_binary_hash": manifest["service-desk-api"], "settings_hash": digest(SETTINGS), "stable_hashes": {path: digest(path) for path in prior["stable_hashes"]}, "main_pids": {service: pid(service) for service in prior["main_pids"]}}
    assert len(s["main_pids"]) >= 2 and all(value != "0" for value in s["main_pids"].values())
    s["base_hashes"] = {str(path.relative_to(old)): digest(path) for path in old.rglob("*") if path.is_file() and not str(path.relative_to(old)).startswith("service-desk/")}
    save(s)
    with open(BACKUP / "service-desk.dump", "wb") as out:
        run(["runuser", "-u", "postgres", "--", "pg_dump", "-Fc", "--no-owner", "--no-acl", "-t", "public.go_service_*", "-d", "tacticalrmm"], stdout=out)
    os.chmod(BACKUP / "service-desk.dump", 0o600)
    run(["pg_restore", "--list", str(BACKUP / "service-desk.dump")], stdout=subprocess.DEVNULL)
    assert (BACKUP / "service-desk.dump").stat().st_size > 1000
    (BACKUP / "BACKUP_READY").touch()
    print("BACKUP_READY", flush=True)


def rollback():
    s = state()
    if digest(FRONT) == s.get("new_front_hash"):
        shutil.copy2(BACKUP / "frontend.conf", FRONT)
        run(["nginx", "-t"])
        run(["systemctl", "reload", "nginx"])
    else:
        assert digest(FRONT) == s["old_front_hash"], "external frontend change; rollback refused"
    if digest(BINARY) == s["new_binary_hash"]:
        shutil.copy2(BACKUP / "service-desk-api", str(BINARY) + ".rollback")
        os.replace(str(BINARY) + ".rollback", BINARY)
        run(["systemctl", "restart", "rmm-service-desk"])
    else:
        assert digest(BINARY) == s["old_binary_hash"], "external binary change; rollback refused"
    (BACKUP / "ROLLED_BACK").touch()
    print("ROLLED_BACK; settings and user data retained", flush=True)


def activate():
    assert (BACKUP / "BACKUP_READY").exists() and not (BACKUP / "ACTIVATED").exists()
    s = state()
    stable(s)
    assert digest(FRONT) == s["old_front_hash"] and digest(BINARY) == s["old_binary_hash"]
    assert digest(SETTINGS) == s["settings_hash"], "settings changed; re-prepare release"
    old, web = pathlib.Path(s["previous_webroot"]), pathlib.Path(s["webroot"])
    assert not web.exists()
    shutil.copytree(old, web, symlinks=True)
    for rel, want in s["base_hashes"].items():
        assert digest(web / rel) == want, rel
    patched = navigation_patch((web / LAYOUT).read_text())
    (web / LAYOUT).write_text(patched)
    s["new_layout_hash"] = digest(web / LAYOUT)
    shutil.copy2(STAGE / "web/service-desk/index.html", web / "service-desk/index.html")
    for asset in (STAGE / "web/assets").iterdir():
        shutil.copy2(asset, web / "service-desk/assets" / asset.name)
    for name in ["env-config.js", "theme-init.js"]:
        shutil.copy2(web / name, web / "service-desk" / name)
    new_front = (BACKUP / "frontend.conf").read_text().replace(str(old), str(web))
    s["new_front_hash"] = hashlib.sha256(new_front.encode()).hexdigest()
    save(s)
    run(["systemd-run", "--quiet", "--unit=" + RELEASE + "-rollback", "--on-active=15m", "/usr/bin/python3", str(STAGE / "rollout.py"), "rollback"])
    try:
        shutil.copy2(STAGE / "service-desk-api", str(BINARY) + ".new")
        os.chmod(str(BINARY) + ".new", 0o755)
        os.replace(str(BINARY) + ".new", BINARY)
        run(["systemctl", "restart", "rmm-service-desk"])
        for _ in range(30):
            try:
                assert json.loads(get("http://127.0.0.1:18085/health/"))["status"] == "ok"
                break
            except (OSError, AssertionError):
                time.sleep(.2)
        else:
            raise RuntimeError("service-desk health failed")
        FRONT.write_text(new_front)
        run(["nginx", "-t"])
        run(["systemctl", "reload", "nginx"])
        stable(s)
        (BACKUP / "ACTIVATED").touch()
        print("ACTIVATED; rollback armed", flush=True)
    except BaseException:
        rollback()
        subprocess.run(["systemctl", "stop", RELEASE + "-rollback.timer"], check=False)
        raise


def verify():
    s = state()
    stable(s)
    assert digest(BINARY) == s["new_binary_hash"] and digest(FRONT) == s["new_front_hash"]
    web = pathlib.Path(s["webroot"])
    for rel, want in s["base_hashes"].items():
        assert digest(web / rel) == (s["new_layout_hash"] if rel == LAYOUT else want), rel
    for action in ["check", "sync"]:
        get("https://api.q-dt.de/service_desk/mail/" + action + "/", 401, "POST")
        get("https://portal.q-dt.de/service_desk/mail/" + action + "/", 404, "POST")
    for route in ["tickets", "documentation"]:
        assert get("https://rmm.q-dt.de/" + route) == (STAGE / "web/service-desk/index.html").read_bytes()
    assert get("https://rmm.q-dt.de/" + LAYOUT) == (web / LAYOUT).read_bytes()
    for asset in (STAGE / "web/assets").iterdir():
        assert get("https://rmm.q-dt.de/service-desk/assets/" + asset.name) == asset.read_bytes()
    assert digest(SETTINGS) == s["settings_hash"], "settings changed during acceptance"
    proof = json.loads((BACKUP / "browser-acceptance.json").read_text())
    for key in ["authenticated_session", "main_navigation", "tickets_and_documentation", "configurable_inboxes", "no_live_mail_or_settings_changes"]:
        assert proof[key], key
    (BACKUP / "VERIFIED").touch()
    run(["systemctl", "stop", RELEASE + "-rollback.timer"])
    print("VERIFIED; rollback timer stopped; main APIs and unrelated frontend assets unchanged", flush=True)


if __name__ == "__main__":
    {"prepare": prepare, "activate": activate, "verify": verify, "rollback": rollback}[sys.argv[1]]()
