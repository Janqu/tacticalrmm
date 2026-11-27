"""Frontend-only preference release; preserves every service binary and stored setting."""
import hashlib,json,os,pathlib,re,shutil,subprocess,sys,urllib.request
RELEASE='qdt-service-desk-20261030-named-views'
STAGE=pathlib.Path('/var/tmp')/RELEASE
BACKUP=pathlib.Path('/var/backups')/RELEASE
FRONT=pathlib.Path('/etc/nginx/sites-enabled/frontend.conf')
def digest(p):return hashlib.sha256(pathlib.Path(p).read_bytes()).hexdigest()
def run(args):subprocess.run(args,check=True)
def pid(s):return subprocess.check_output(['systemctl','show',s,'-p','MainPID','--value'],text=True).strip()
def save(s):(BACKUP/'state.json').write_text(json.dumps(s,indent=2))
def state():return json.loads((BACKUP/'state.json').read_text())
def get(url):return urllib.request.urlopen(url,timeout=15).read()
def stable(s):
 for p,want in s['stable_hashes'].items():assert digest(p)==want,p
 for service,want in s['main_pids'].items():assert pid(service)==want,service
def prepare():
 assert os.geteuid()==0 and not BACKUP.exists()
 for rel,want in json.loads((STAGE/'manifest.json').read_text()).items():assert digest(STAGE/rel)==want,rel
 roots=set(re.findall(r'root\s+([^;]+);',FRONT.read_text()));assert len(roots)==1
 old=pathlib.Path(next(iter(roots)));assert old.name=='qdt-documentation-word-pages-20261029-r3'
 BACKUP.mkdir(mode=0o700);shutil.copy2(FRONT,BACKUP/'frontend.conf')
 prior=json.loads(pathlib.Path('/var/backups/qdt-service-desk-20261029-view-preferences/state.json').read_text())
 paths=set(prior['stable_hashes'])|{'/opt/rmm-go-trial/service-desk-api','/etc/nginx/sites-enabled/rmm.conf','/etc/caddy/Caddyfile','/var/lib/qdt-rmm/service-desk/service-desk.json'}
 services=set(prior['main_pids'])|{'rmm-service-desk'}
 s={'previous_webroot':str(old),'webroot':str(old.parent/RELEASE),'old_front_hash':digest(FRONT),'stable_hashes':{p:digest(p) for p in paths},'main_pids':{svc:pid(svc) for svc in services},'base_hashes':{str(p.relative_to(old)):digest(p) for p in old.rglob('*') if p.is_file() and p!=old/'service-desk/index.html'}}
 assert all(value!='0' for value in s['main_pids'].values());save(s);(BACKUP/'BACKUP_READY').touch();print('BACKUP_READY')
def rollback():
 s=state();assert digest(FRONT) in [s['old_front_hash'],s.get('new_front_hash')]
 shutil.copy2(BACKUP/'frontend.conf',FRONT);run(['nginx','-t']);run(['systemctl','reload','nginx']);(BACKUP/'ROLLED_BACK').touch();print('ROLLED_BACK')
def activate():
 assert (BACKUP/'BACKUP_READY').exists() and not (BACKUP/'ACTIVATED').exists()
 s=state();stable(s);assert digest(FRONT)==s['old_front_hash'];old,web=pathlib.Path(s['previous_webroot']),pathlib.Path(s['webroot']);assert not web.exists();shutil.copytree(old,web,symlinks=True)
 for rel,want in s['base_hashes'].items():assert digest(web/rel)==want,rel
 shutil.copy2(STAGE/'web/service-desk/index.html',web/'service-desk/index.html')
 for asset in (STAGE/'web/assets').iterdir():
  target=web/'service-desk/assets'/asset.name
  if target.exists():assert digest(target)==digest(asset),'existing asset collision'
  shutil.copy2(asset,target)
 new=(BACKUP/'frontend.conf').read_text().replace(str(old),str(web));s['new_front_hash']=hashlib.sha256(new.encode()).hexdigest();save(s)
 run(['systemd-run','--quiet','--unit='+RELEASE+'-rollback','--on-active=15m','/usr/bin/python3',str(STAGE/'rollout.py'),'rollback'])
 try:
  FRONT.write_text(new);run(['nginx','-t']);run(['systemctl','reload','nginx']);stable(s);(BACKUP/'ACTIVATED').touch();print('ACTIVATED; rollback armed')
 except BaseException:
  rollback();subprocess.run(['systemctl','stop',RELEASE+'-rollback.timer']);raise
def verify():
 s=state();stable(s);assert digest(FRONT)==s['new_front_hash'];web=pathlib.Path(s['webroot'])
 for rel,want in s['base_hashes'].items():assert digest(web/rel)==want,rel
 for route in ['tickets','tickets/settings']:assert get('https://rmm.q-dt.de/'+route)==(STAGE/'web/service-desk/index.html').read_bytes()
 assert get('https://rmm.q-dt.de/documentation')==(pathlib.Path(s['previous_webroot'])/'service-desk/word-index.html').read_bytes()
 for asset in (STAGE/'web/assets').iterdir():assert get('https://rmm.q-dt.de/service-desk/assets/'+asset.name)==asset.read_bytes()
 proof=json.loads((BACKUP/'browser-acceptance.json').read_text())
 for key in ['authenticated_session','named_views_persist','switching_verified','update_delete_restore_verified','documentation_preserved','context_links_preserved']:assert proof[key],key
 run(['systemctl','stop',RELEASE+'-rollback.timer']);(BACKUP/'VERIFIED').touch();print('VERIFIED; binaries, processes, server settings and unrelated frontend assets unchanged')
if __name__=='__main__':{'prepare':prepare,'activate':activate,'rollback':rollback,'verify':verify}[sys.argv[1]]()
