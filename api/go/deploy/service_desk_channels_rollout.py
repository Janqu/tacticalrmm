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

RELEASE = "qdt-service-desk-20261029-channels-settings"
STAGE = pathlib.Path("/var/tmp") / RELEASE
BACKUP = pathlib.Path("/var/backups") / RELEASE
FRONT = pathlib.Path("/etc/nginx/sites-enabled/frontend.conf")
BINARY = pathlib.Path("/opt/rmm-go-trial/service-desk-api")
SETTINGS = pathlib.Path("/var/lib/qdt-rmm/service-desk/service-desk.json")
API = pathlib.Path("/etc/nginx/sites-enabled/rmm.conf")
CADDY = pathlib.Path("/etc/caddy/Caddyfile")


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
    assert old.name == "qdt-service-desk-20261029-inboxes"
    BACKUP.mkdir(mode=0o700)
    for source, name in [(FRONT, "frontend.conf"), (BINARY, "service-desk-api"), (SETTINGS, "service-desk.json"), (API, "api.conf"), (CADDY, "Caddyfile")]:
        shutil.copy2(source, BACKUP / name)
    os.chmod(BACKUP / "service-desk.json", 0o600)
    prior = json.loads(pathlib.Path("/var/backups/qdt-service-desk-20261029-inboxes/state.json").read_text())
    s = {"previous_webroot": str(old), "webroot": str(old.parent / RELEASE), "old_front_hash": digest(FRONT), "old_binary_hash": digest(BINARY), "new_binary_hash": manifest["service-desk-api"], "settings_hash": digest(SETTINGS), "stable_hashes": {path: digest(path) for path in prior["stable_hashes"] if path not in [str(API),str(CADDY)]}, "main_pids": {service: pid(service) for service in prior["main_pids"]}}
    s["old_api_hash"],s["old_caddy_hash"] = digest(API),digest(CADDY)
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
    assert digest(FRONT) in [s["old_front_hash"],s.get("new_front_hash")],"external frontend change; rollback refused"
    assert digest(BINARY) in [s["old_binary_hash"],s["new_binary_hash"]],"external binary change; rollback refused"
    for path,name,key in [(API,"api.conf","api"),(CADDY,"Caddyfile","caddy")]:
        current=digest(path)
        assert current in [s["old_"+key+"_hash"],s.get("new_"+key+"_hash")],"external proxy change; rollback refused"
        if current==s.get("new_"+key+"_hash"): shutil.copy2(BACKUP/name,path)
    run(["caddy","reload","--config",str(CADDY)],stdout=subprocess.DEVNULL)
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
    assert digest(API) == s["old_api_hash"] and digest(CADDY) == s["old_caddy_hash"]
    assert digest(SETTINGS) == s["settings_hash"], "settings changed; re-prepare release"
    old, web = pathlib.Path(s["previous_webroot"]), pathlib.Path(s["webroot"])
    assert not web.exists()
    shutil.copytree(old, web, symlinks=True)
    for rel, want in s["base_hashes"].items():
        assert digest(web / rel) == want, rel
    shutil.copy2(STAGE / "web/service-desk/index.html", web / "service-desk/index.html")
    for asset in (STAGE / "web/assets").iterdir():
        shutil.copy2(asset, web / "service-desk/assets" / asset.name)
    for name in ["env-config.js", "theme-init.js"]:
        shutil.copy2(web / name, web / "service-desk" / name)
    new_front = (BACKUP / "frontend.conf").read_text().replace(str(old), str(web))
    location = "    location = /tickets/settings {\n        root " + str(web) + ";\n        try_files /service-desk/index.html =404;\n        add_header Cache-Control \"no-store\";\n        add_header X-Content-Type-Options \"nosniff\" always;\n        add_header X-Frame-Options \"DENY\" always;\n    }\n\n"
    assert "location = /tickets/settings" not in new_front
    assert new_front.count("    location = /tickets {")==1
    new_front = new_front.replace("    location = /tickets {",location + "    location = /tickets {",1)
    new_api = (BACKUP / "api.conf").read_text()
    assert new_api.count("    location ^~ /service_desk/ {")==1
    webhook = "    location = /service_desk/whatsapp/webhook/ {\n        access_log off;\n        proxy_pass http://127.0.0.1:18085;\n        proxy_set_header Host $host;\n        proxy_set_header X-Forwarded-For $remote_addr;\n        proxy_set_header X-Forwarded-Proto https;\n    }\n\n"
    new_api = new_api.replace("    location ^~ /service_desk/ {",webhook + "    location ^~ /service_desk/ {",1)
    new_caddy = (BACKUP / "Caddyfile").read_text()
    assert new_caddy.count("\t\tformat json")==1
    new_caddy = new_caddy.replace("\t\tformat json", "\t\tformat filter {\n\t\t\twrap json\n\t\t\tfields {\n\t\t\t\trequest>uri query {\n\t\t\t\t\treplace hub.verify_token REDACTED\n\t\t\t\t}\n\t\t\t}\n\t\t}",1)
    candidate = BACKUP / "Caddyfile.candidate"; candidate.write_text(new_caddy)
    run(["caddy","validate","--config",str(candidate),"--adapter","caddyfile"],stdout=subprocess.DEVNULL)
    s["new_front_hash"] = hashlib.sha256(new_front.encode()).hexdigest()
    s["new_api_hash"] = hashlib.sha256(new_api.encode()).hexdigest()
    s["new_caddy_hash"] = hashlib.sha256(new_caddy.encode()).hexdigest()
    save(s)
    run(["systemd-run", "--quiet", "--unit=" + RELEASE + "-rollback", "--on-active=15m", "/usr/bin/python3", str(STAGE / "rollout.py"), "rollback"])
    try:
        sql = "BEGIN; SET LOCAL lock_timeout='5s'; SET LOCAL statement_timeout='60s';\n" + (STAGE / "061_service_desk_whatsapp.sql").read_text() + "\nCOMMIT;"
        subprocess.run(["runuser","-u","postgres","--","psql","-X","-v","ON_ERROR_STOP=1","-d","tacticalrmm"],input=sql,text=True,check=True,stdout=subprocess.DEVNULL)
        env={}
        for line in pathlib.Path("/root/rmm-go-trial-20260927/api.env").read_text().splitlines():
            if "=" in line and not line.lstrip().startswith("#"):
                key,value=line.split("=",1);env[key]=value.strip().strip(chr(34)).strip(chr(39))
        from urllib.parse import urlparse
        role=urlparse(env["DATABASE_URL"]).username;assert re.fullmatch(r"[a-z_][a-z0-9_]*",role)
        grant='GRANT SELECT,INSERT,UPDATE,DELETE ON TABLE go_service_whatsapp_message TO "'+role+'"; GRANT USAGE,SELECT ON SEQUENCE go_service_whatsapp_message_id_seq TO "'+role+'";'
        subprocess.run(["runuser","-u","postgres","--","psql","-X","-v","ON_ERROR_STOP=1","-d","tacticalrmm"],input=grant,text=True,check=True,stdout=subprocess.DEVNULL)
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
        FRONT.write_text(new_front); API.write_text(new_api); CADDY.write_text(new_caddy)
        run(["caddy","reload","--config",str(CADDY)],stdout=subprocess.DEVNULL)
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
        assert digest(web / rel) == want, rel
    for action in ["check", "sync"]:
        get("https://api.q-dt.de/service_desk/mail/" + action + "/", 401, "POST")
        get("https://portal.q-dt.de/service_desk/mail/" + action + "/", 404, "POST")
    assert digest(API)==s["new_api_hash"] and digest(CADDY)==s["new_caddy_hash"]
    get("https://api.q-dt.de/service_desk/whatsapp/settings/",401)
    get("https://api.q-dt.de/service_desk/whatsapp/webhook/",404)
    get("https://portal.q-dt.de/service_desk/whatsapp/settings/",404)
    get("https://api.q-dt.de/service_desk/mail/1/import/",401,"POST")
    marker = "qdt-whatsapp-redaction-" + str(time.time_ns())
    get("https://api.q-dt.de/service_desk/whatsapp/webhook/?hub.verify_token=nonsecret-log-probe&hub.challenge="+marker,404)
    redacted=False
    for _ in range(20):
        lines=subprocess.check_output(["tail","-n","150","/var/log/caddy/caddy.log"],text=True)
        for line in lines.splitlines():
            try: uri=json.loads(line).get("request",{}).get("uri","")
            except json.JSONDecodeError: continue
            if marker in uri:
                assert "nonsecret-log-probe" not in uri and "REDACTED" in uri,"verification token was not redacted"
                redacted=True
        if redacted: break
        time.sleep(.1)
    assert redacted,"redacted access-log proof missing"
    (BACKUP/"proxy-log-redaction.json").write_text(json.dumps({"verified":True,"probe":marker}))
    for route in ["tickets", "documentation", "tickets/settings"]:
        assert get("https://rmm.q-dt.de/" + route) == (STAGE / "web/service-desk/index.html").read_bytes()
    for asset in (STAGE / "web/assets").iterdir():
        assert get("https://rmm.q-dt.de/service-desk/assets/" + asset.name) == asset.read_bytes()
    assert digest(SETTINGS) == s["settings_hash"], "settings changed during acceptance"
    proof = json.loads((BACKUP / "browser-acceptance.json").read_text())
    for key in ["authenticated_session", "settings_separate_from_tickets", "management_sections", "whatsapp_settings", "no_live_messages_or_settings_changes"]:
        assert proof[key], key
    (BACKUP / "VERIFIED").touch()
    run(["systemctl", "stop", RELEASE + "-rollback.timer"])
    print("VERIFIED; rollback timer stopped; main APIs and unrelated frontend assets unchanged", flush=True)


if __name__ == "__main__":
    {"prepare": prepare, "activate": activate, "verify": verify, "rollback": rollback}[sys.argv[1]]()
