"""Publish frozen RMM, Service Desk and portal builds without restarting APIs."""
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys

RELEASE="qdt-web-20261117"
STAGE=Path('/var/tmp')/RELEASE
BACKUP=Path('/var/backups')/RELEASE
FRONT=Path('/etc/nginx/sites-enabled/frontend.conf')
PORTAL=Path('/etc/nginx/sites-enabled/portal-service-desk.conf')
OLD_WEB=Path('/var/www/rmm/releases/qdt-customer-portal-20261117')
OLD_PORTAL=Path('/var/www/qdt-customer-portal/releases/qdt-customer-portal-20261117')

spec=importlib.util.spec_from_file_location('release_helpers',STAGE/'legacy.py')
m=importlib.util.module_from_spec(spec)
spec.loader.exec_module(m)
m.STAGE,m.BACKUP=STAGE,BACKUP

def prepare():
    assert os.geteuid()==0 and not BACKUP.exists()
    m.manifest()
    assert set(re.findall(r'root\s+([^;]+);',FRONT.read_text()))=={str(OLD_WEB)}
    assert set(re.findall(r'root\s+([^;]+);',PORTAL.read_text()))=={str(OLD_PORTAL)}
    BACKUP.mkdir(mode=0o700)
    shutil.copy2(FRONT,BACKUP/'frontend.conf');shutil.copy2(PORTAL,BACKUP/'portal.conf')
    prior=json.loads(Path('/var/backups/qdt-customer-portal-20261117/state.json').read_text())
    paths=set(prior['stable_hashes'])|{'/opt/rmm-go-trial/service-desk-api','/etc/rmm-go-trial-agent-release.env'}
    paths-={str(FRONT),str(PORTAL)}
    services=set(prior['main_pids'])|{'rmm-service-desk.service'}
    state={'stable_hashes':{p:m.digest(p) for p in paths},'main_pids':{s:m.pid(s) for s in services},
        'webroot':str(OLD_WEB.parent/RELEASE),'portal_webroot':str(OLD_PORTAL.parent/RELEASE),
        'old_front_hash':m.digest(FRONT),'old_portal_hash':m.digest(PORTAL),
        'old_web_hashes':{str(p.relative_to(OLD_WEB)):m.digest(p) for p in OLD_WEB.rglob('*') if p.is_file()},
        'old_portal_hashes':{str(p.relative_to(OLD_PORTAL)):m.digest(p) for p in OLD_PORTAL.rglob('*') if p.is_file()}}
    assert all(p!='0' for p in state['main_pids'].values())
    m.save(state);(BACKUP/'BACKUP_READY').touch()
    print('BACKUP_READY; nginx configs, old web hashes and all API processes captured')

def rollback():
    v=m.state()
    assert m.digest(FRONT) in (v['old_front_hash'],v.get('new_front_hash'))
    assert m.digest(PORTAL) in (v['old_portal_hash'],v.get('new_portal_hash'))
    m.replace_file(BACKUP/'frontend.conf',FRONT);m.replace_file(BACKUP/'portal.conf',PORTAL)
    m.run(['nginx','-t']);m.run(['systemctl','reload','nginx'])
    (BACKUP/'ROLLED_BACK').touch();print('ROLLED_BACK; API processes, database and agent channel retained')

def copy_files(source,destination,preserve=()):
    for file in source.rglob('*'):
        if not file.is_file():continue
        rel=file.relative_to(source)
        if str(rel) in preserve:continue
        target=destination/rel;target.parent.mkdir(parents=True,exist_ok=True)
        m.replace_file(file,target)

def activate():
    assert (BACKUP/'BACKUP_READY').exists() and not (BACKUP/'ACTIVATED').exists()
    m.manifest();v=m.state();m.stable(v)
    assert m.digest(FRONT)==v['old_front_hash'] and m.digest(PORTAL)==v['old_portal_hash']
    web,portal=Path(v['webroot']),Path(v['portal_webroot'])
    assert not web.exists() and not portal.exists()
    shutil.copytree(OLD_WEB,web,symlinks=True,copy_function=os.link)
    shutil.copytree(OLD_PORTAL,portal,symlinks=True,copy_function=os.link)
    copy_files(STAGE/'main',web,preserve=('env-config.js',))
    m.replace_file(STAGE/'service-desk/service-desk/index.html',web/'service-desk/index.html')
    copy_files(STAGE/'service-desk/assets',web/'service-desk/assets')
    m.replace_file(STAGE/'portal/portal/index.html',portal/'portal/index.html')
    copy_files(STAGE/'portal/assets',portal/'assets')
    assert m.digest(web/'env-config.js')==m.digest(OLD_WEB/'env-config.js')
    for rel in ['service-desk/word-index.html','remote-background/index.html','patch-management-assets/index.html']:
        if (OLD_WEB/rel).is_file():assert m.digest(web/rel)==m.digest(OLD_WEB/rel),rel
    front=(BACKUP/'frontend.conf').read_text().replace(str(OLD_WEB),str(web))
    # Vite's PDF worker uses an ES-module suffix; keep its JavaScript MIME explicit.
    anchor='    location ~ \\.(?:js|css|map|png|jpg|jpeg|gif|svg|ico|webp|woff2?|ttf|eot)$ {'
    assert front.count(anchor)==1
    front=front.replace(anchor,'    location ~ \\.mjs$ {\n        root '+str(web)+';\n        default_type application/javascript;\n        try_files $uri =404;\n        add_header X-Content-Type-Options nosniff always;\n    }\n'+anchor)
    portal_config=(BACKUP/'portal.conf').read_text().replace(str(OLD_PORTAL),str(portal))
    v['new_front_hash']=hashlib.sha256(front.encode()).hexdigest();v['new_portal_hash']=hashlib.sha256(portal_config.encode()).hexdigest();m.save(v)
    (BACKUP/'new-frontend.conf').write_text(front);(BACKUP/'new-portal.conf').write_text(portal_config)
    m.run(['systemd-run','--quiet','--unit='+RELEASE+'-rollback','--on-active=15m','/usr/bin/python3',str(STAGE/'rollout.py'),'rollback'])
    try:
        m.replace_file(BACKUP/'new-frontend.conf',FRONT);m.replace_file(BACKUP/'new-portal.conf',PORTAL)
        m.run(['nginx','-t']);m.run(['systemctl','reload','nginx']);m.stable(v)
        (BACKUP/'ACTIVATED').touch();print('ACTIVATED; all web entries switched; rollback timer armed')
    except BaseException:
        rollback();m.run(['systemctl','stop',RELEASE+'-rollback.timer']);raise

def verify():
    assert (BACKUP/'ACTIVATED').exists();v=m.state();m.manifest();m.stable(v)
    assert m.digest(FRONT)==v['new_front_hash'] and m.digest(PORTAL)==v['new_portal_hash']
    for root,key in ((OLD_WEB,'old_web_hashes'),(OLD_PORTAL,'old_portal_hashes')):
        for rel,want in v[key].items():assert m.digest(root/rel)==want,rel
    for path in ['', 'login','inventory','reports']:
        assert m.request('https://rmm.q-dt.de/'+path)==(STAGE/'main/index.html').read_bytes()
    for path in ['tickets','tickets/settings']:
        assert m.request('https://rmm.q-dt.de/'+path)==(STAGE/'service-desk/service-desk/index.html').read_bytes()
    assert m.request('https://portal.q-dt.de/')==(STAGE/'portal/portal/index.html').read_bytes()
    assert m.request('https://rmm.q-dt.de/documentation')==(OLD_WEB/'service-desk/word-index.html').read_bytes()
    verified=0
    for source,base,preserve in ((STAGE/'main','https://rmm.q-dt.de/',{'env-config.js'}),(STAGE/'service-desk/assets','https://rmm.q-dt.de/service-desk/assets/',set()),(STAGE/'portal/assets','https://portal.q-dt.de/assets/',set())):
        for file in source.rglob('*'):
            if not file.is_file() or str(file.relative_to(source)) in preserve:continue
            rel=str(file.relative_to(source));assert m.request(base+rel)==file.read_bytes(),rel;verified+=1
    m.request('https://api.q-dt.de/service_desk/tickets/',expect=401)
    m.request('https://portal.q-dt.de/service_desk/settings/',expect=404)
    proof={'web_files_verified':verified,'old_releases_preserved':True,'api_processes_preserved':True,'agent_channel_preserved':True,'customer_messages_sent':False}
    (BACKUP/'acceptance.json').write_text(json.dumps(proof,indent=2));m.stable(v)
    m.run(['systemctl','stop',RELEASE+'-rollback.timer']);(BACKUP/'VERIFIED').touch()
    print('VERIFIED; full public assets and routes passed; rollback timer stopped')

if __name__=='__main__':
    {'prepare':prepare,'activate':activate,'verify':verify,'rollback':rollback}[sys.argv[1]]()
