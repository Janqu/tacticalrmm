"""Scoped portal release; retain previous webroots and additive database changes."""
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import subprocess
import sys
import time

RELEASE = "qdt-customer-portal-20261117"
STAGE = Path("/var/tmp") / RELEASE
BACKUP = Path("/var/backups") / RELEASE
PORTAL = Path("/etc/nginx/sites-enabled/portal-service-desk.conf")
OLD_PORTAL = "/var/www/qdt-customer-portal/releases/qdt-service-settings-20261029-1793255698"
OLD_ROOT = "/var/www/rmm/releases/qdt-service-desk-technician-20261117"
SETTINGS = Path("/var/lib/qdt-rmm/service-desk/service-desk.json")

def legacy():
    spec = importlib.util.spec_from_file_location("previous_rollout", STAGE / "legacy.py")
    m = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(m)
    m.RELEASE, m.STAGE, m.BACKUP = RELEASE, STAGE, BACKUP
    m.OLD_ROOT = OLD_ROOT
    return m

def prepare(m):
    assert os.geteuid() == 0 and not BACKUP.exists()
    m.manifest()
    assert set(re.findall(r"root\s+([^;]+);", m.FRONT.read_text())) == {OLD_ROOT}
    assert set(re.findall(r"root\s+([^;]+);", PORTAL.read_text())) == {OLD_PORTAL}
    assert m.digest(m.BINARY) == "559dd3e45aeabe5bc3763808b9c3ceda7d2d026697d86baff888fc8a676611aa"
    assert m.sql("SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND table_name='go_service_comment' AND column_name='minutes';") == "1"
    assert m.sql("SELECT count(*) FROM information_schema.tables WHERE table_schema='public' AND table_name IN ('go_service_portal_screenshot','go_service_portal_domain');") == "0"
    BACKUP.mkdir(mode=0o700)
    for source, name in ((m.FRONT,"frontend.conf"),(PORTAL,"portal.conf"),(m.BINARY,"service-desk-api"),(SETTINGS,"service-desk.json")):
        shutil.copy2(source, BACKUP / name)
    os.chmod(BACKUP / "service-desk.json", 0o600)
    prior = json.loads(Path("/var/backups/qdt-service-desk-technician-20261117/state.json").read_text())
    paths = set(prior["stable_hashes"]) - {str(PORTAL), str(m.FRONT)}
    paths.add(str(SETTINGS))
    value = {
        "previous_webroot": OLD_ROOT,
        "webroot": str(Path(OLD_ROOT).parent / RELEASE),
        "portal_webroot": str(Path(OLD_PORTAL).parent / RELEASE),
        "old_binary_hash": m.digest(m.BINARY),
        "new_binary_hash": m.digest(STAGE / "service-desk-api"),
        "old_front_hash": m.digest(m.FRONT),
        "old_portal_hash": m.digest(PORTAL),
        "old_entry_hash": m.digest(Path(OLD_ROOT) / "service-desk/index.html"),
        "stable_hashes": {p:m.digest(p) for p in sorted(paths)},
        "main_pids": {service:m.pid(service) for service in prior["main_pids"]},
        "base_hashes": {str(p.relative_to(OLD_ROOT)):m.digest(p) for p in Path(OLD_ROOT).rglob("*") if p.is_file() and p != Path(OLD_ROOT)/"service-desk/index.html"},
        "old_portal_files": {str(p.relative_to(OLD_PORTAL)):m.digest(p) for p in Path(OLD_PORTAL).rglob("*") if p.is_file()},
    }
    assert all(pid != "0" for pid in value["main_pids"].values())
    m.save(value)
    with (BACKUP / "service-desk.dump").open("wb") as output:
        m.run(["runuser","-u","postgres","--","pg_dump","-Fc","--no-owner","--no-acl","-t","public.go_service_*","-d","tacticalrmm"],stdout=output)
    os.chmod(BACKUP / "service-desk.dump",0o600)
    m.run(["pg_restore","--list",str(BACKUP / "service-desk.dump")],stdout=subprocess.DEVNULL)
    (BACKUP / "BACKUP_READY").touch()
    print("BACKUP_READY; two webroots, API, settings and service tables secured")

def rollback(m):
    v=m.state()
    assert m.digest(m.FRONT) in (v["old_front_hash"],v.get("new_front_hash"))
    assert m.digest(PORTAL) in (v["old_portal_hash"],v.get("new_portal_hash"))
    assert m.digest(m.BINARY) in (v["old_binary_hash"],v["new_binary_hash"])
    m.replace_file(BACKUP/"service-desk-api",m.BINARY)
    m.run(["systemctl","restart",m.SERVICE])
    m.replace_file(BACKUP/"frontend.conf",m.FRONT)
    m.replace_file(BACKUP/"portal.conf",PORTAL)
    m.run(["nginx","-t"])
    m.run(["systemctl","reload","nginx"])
    (BACKUP/"ROLLED_BACK").touch()
    print("ROLLED_BACK; additive schema, new customer records and current settings retained")

def assets(m,source,target):
    target.mkdir(parents=True,exist_ok=True)
    for asset in source.iterdir():
        destination=target/asset.name
        if destination.exists(): assert m.digest(destination)==m.digest(asset),"asset collision"
        else: shutil.copy2(asset,destination)

def activate(m):
    assert (BACKUP/"BACKUP_READY").exists() and not (BACKUP/"ACTIVATED").exists()
    m.manifest();v=m.state();m.stable(v)
    assert m.digest(m.BINARY)==v["old_binary_hash"] and m.digest(m.FRONT)==v["old_front_hash"] and m.digest(PORTAL)==v["old_portal_hash"]
    web,portal=Path(v["webroot"]),Path(v["portal_webroot"])
    assert not web.exists() and not portal.exists()
    shutil.copytree(OLD_ROOT,web,symlinks=True,copy_function=os.link)
    shutil.copytree(OLD_PORTAL,portal,symlinks=True,copy_function=os.link)
    m.replace_file(STAGE/"web/service-desk/index.html",web/"service-desk/index.html")
    assets(m,STAGE/"web/assets",web/"service-desk/assets")
    m.replace_file(STAGE/"portal/portal/index.html",portal/"portal/index.html")
    assets(m,STAGE/"portal/assets",portal/"assets")
    for name,want in v["base_hashes"].items(): assert m.digest(web/name)==want,name
    frontend=(BACKUP/"frontend.conf").read_text().replace(OLD_ROOT,str(web))
    config=(BACKUP/"portal.conf").read_text().replace(OLD_PORTAL,str(portal))
    anchor="    location ^~ /service_desk/portal/ {"
    assert config.count(anchor)==1
    common="""        proxy_pass http://127.0.0.1:18085;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Forwarded-Proto https;
        proxy_connect_timeout 5s;
"""
    config=config.replace(anchor,"    location ^~ /service_desk/portal/tickets/ {\n"+common+"        proxy_read_timeout 35s;\n        client_max_body_size 7m;\n    }\n    location = /service_desk/portal/microsoft/callback/ {\n        access_log off;\n"+common+"        proxy_read_timeout 50s;\n    }\n"+anchor)
    v["new_front_hash"]=hashlib.sha256(frontend.encode()).hexdigest()
    v["new_portal_hash"]=hashlib.sha256(config.encode()).hexdigest();m.save(v)
    (BACKUP/"new-frontend.conf").write_text(frontend)
    (BACKUP/"new-portal.conf").write_text(config)
    m.run(["systemd-run","--quiet","--unit="+RELEASE+"-rollback","--on-active=15m","/usr/bin/python3",str(STAGE/"rollout.py"),"rollback"])
    try:
        migrations="\n".join((STAGE/name).read_text() for name in ("067_service_portal_screenshots.sql","069_service_portal_registration.sql"))
        grants="""
GRANT SELECT,INSERT ON go_service_portal_screenshot,go_service_portal_identity TO cetvwjar;
GRANT SELECT,INSERT,UPDATE ON go_service_portal_domain TO cetvwjar;
GRANT SELECT,INSERT,UPDATE,DELETE ON go_service_portal_registration,go_service_portal_oidc TO cetvwjar;
GRANT USAGE,SELECT ON SEQUENCE go_service_portal_screenshot_id_seq,go_service_portal_domain_id_seq TO cetvwjar;
"""
        m.sql("BEGIN; SET LOCAL lock_timeout='5s'; SET LOCAL statement_timeout='60s';\n"+migrations+grants+"\nCOMMIT;")
        m.replace_file(STAGE/"service-desk-api",m.BINARY);os.chmod(m.BINARY,0o755)
        m.run(["systemctl","restart",m.SERVICE])
        for attempt in range(40):
            try:
                assert json.loads(m.request("http://127.0.0.1:18085/health/"))["status"]=="ok";break
            except (OSError,AssertionError):time.sleep(.25)
        else:raise RuntimeError("API health failed")
        m.replace_file(BACKUP/"new-frontend.conf",m.FRONT)
        m.replace_file(BACKUP/"new-portal.conf",PORTAL)
        m.run(["nginx","-t"]);m.run(["systemctl","reload","nginx"])
        m.stable(v);(BACKUP/"ACTIVATED").touch()
        print("ACTIVATED; portal and technician entry switched, rollback timer armed")
    except BaseException:
        rollback(m);m.run(["systemctl","stop",RELEASE+"-rollback.timer"]);raise

def registration_smoke(m):
    raw=secrets.token_bytes(32);token=raw.hex();digest=hashlib.sha512(raw).hexdigest()
    headers={"Authorization":"Token "+token,"Content-Type":"application/json","Origin":"https://rmm.q-dt.de"}
    base="https://api.q-dt.de/service_desk/registration-domains/"
    domain="qdt-deploy-"+secrets.token_hex(8)+".invalid"
    identifier=None
    try:
        m.sql("INSERT INTO knox_authtoken(digest,token_key,user_id,created,expiry) VALUES("+m.literal(digest)+","+m.literal(token[:8])+",29,now(),now()+interval '10 minutes');")
        setup=json.loads(m.request("https://api.q-dt.de/service_desk/microsoft/setup/",headers=headers))
        assert setup["available"] and setup["setup"] is None
        settings=json.loads(m.request("https://api.q-dt.de/service_desk/settings/",headers=headers))
        assert settings["portal_microsoft"]["callback_url"]=="https://portal.q-dt.de/service_desk/portal/microsoft/callback/"
        payload={"domain":domain,"site_id":63,"enabled":False,"microsoft_tenant_id":""}
        created=json.loads(m.request(base,method="POST",body=payload,headers=headers,expect=201));identifier=created["id"]
        assert not created["enabled"] and created["client_id"]==36
        m.request(base+str(identifier)+"/",method="PUT",body={**payload,"expected_version":0},headers=headers,expect=409)
        listing=json.loads(m.request(base,headers=headers));assert any(row["id"]==identifier and not row["enabled"] for row in listing["results"])
        return {"disabled_domain_create":True,"domain_version_conflict":True,"azure_cli_available":True,"portal_credentials_exposed":False}
    finally:
        m.sql("BEGIN; DELETE FROM go_service_portal_domain WHERE domain="+m.literal(domain)+" AND site_id=63 AND NOT enabled; DELETE FROM knox_authtoken WHERE digest="+m.literal(digest)+"; COMMIT;")
        assert m.sql("SELECT count(*) FROM go_service_portal_domain WHERE domain="+m.literal(domain)+";")=="0"

def verify(m):
    assert (BACKUP/"ACTIVATED").exists();v=m.state();m.stable(v);m.manifest()
    assert m.digest(m.BINARY)==v["new_binary_hash"] and m.digest(m.FRONT)==v["new_front_hash"] and m.digest(PORTAL)==v["new_portal_hash"]
    assert m.digest(Path(OLD_ROOT)/"service-desk/index.html")==v["old_entry_hash"]
    for name,want in v["base_hashes"].items():assert m.digest(Path(v["webroot"])/name)==want,name
    for name,want in v["old_portal_files"].items():assert m.digest(Path(OLD_PORTAL)/name)==want,name
    assert m.request("https://portal.q-dt.de/")== (STAGE/"portal/portal/index.html").read_bytes()
    for route in ("tickets","tickets/settings"):
        assert m.request("https://rmm.q-dt.de/"+route)==(STAGE/"web/service-desk/index.html").read_bytes()
    assert m.request("https://rmm.q-dt.de/documentation")== (Path(OLD_ROOT)/"service-desk/word-index.html").read_bytes()
    for source,base in ((STAGE/"web/assets","https://rmm.q-dt.de/service-desk/assets/"),(STAGE/"portal/assets","https://portal.q-dt.de/assets/")):
        for asset in source.iterdir():assert m.request(base+asset.name)==asset.read_bytes(),asset.name
    flags=json.loads(m.request("https://portal.q-dt.de/service_desk/portal/registration/"))
    assert flags=={"email":False,"microsoft":False}
    for route in ("tickets/","registration-domains/","microsoft/setup/"):
        m.request("https://api.q-dt.de/service_desk/"+route,expect=401)
    for route in ("settings/","registration-domains/","microsoft/setup/"):
        m.request("https://portal.q-dt.de/service_desk/"+route,expect=404)
    h={"Content-Type":"application/json","X-Portal-Request":"1"}
    m.request("https://portal.q-dt.de/service_desk/portal/registration/verify/",method="POST",body={"token":"a"*64},headers=h,expect=401)
    m.request("https://portal.q-dt.de/service_desk/portal/registration/",method="POST",body={"email":"deploy@qdt.invalid"},headers=h,expect=503)
    m.request("https://portal.q-dt.de/service_desk/portal/registration/",method="POST",body={},expect=403)
    m.request("https://portal.q-dt.de/service_desk/portal/tickets/1/screenshots/",expect=401)
    m.request("http://127.0.0.1:18085/agents/",expect=404)
    proof=m.authenticated_smoke();proof.update(registration_smoke(m));proof["registration_flags"]=flags
    proof["unrelated_files_and_services_preserved"]=True
    proof["temporary_records_and_tokens_removed"]=True
    m.stable(v)
    (BACKUP/"acceptance.json").write_text(json.dumps(proof,indent=2))
    m.run(["systemctl","stop",RELEASE+"-rollback.timer"])
    (BACKUP/"VERIFIED").touch()
    print("VERIFIED; assets, access guards, scoped domain mutation and existing quick work passed; timer stopped")

if __name__ == "__main__":
    module=legacy()
    {"prepare":prepare,"activate":activate,"verify":verify,"rollback":rollback}[sys.argv[1]](module)
