"""Isolated frontend rollout for directly editable document pages."""
import hashlib,json,os,pathlib,re,shutil,subprocess,sys,time,urllib.request,urllib.error
RELEASE='qdt-documentation-editable-pages-20261030'
STAGE=pathlib.Path('/var/tmp')/RELEASE
BACKUP=pathlib.Path('/var/backups')/RELEASE
FRONT=pathlib.Path('/etc/nginx/sites-enabled/frontend.conf')
def run(args):subprocess.run(args,check=True)
def digest(p):return hashlib.sha256(pathlib.Path(p).read_bytes()).hexdigest()
def pid(s):return subprocess.check_output(['systemctl','show',s,'-p','MainPID','--value'],text=True).strip()
def get(url,status=200,method='GET'):
 try:response=urllib.request.urlopen(urllib.request.Request(url,method=method),timeout=15)
 except urllib.error.HTTPError as e:response=e
 data=response.read();assert response.status==status,(url,response.status);return data

def state():return json.loads((BACKUP/'state.json').read_text())
def stable(s):
 for p,want in s['stable_hashes'].items():assert digest(p)==want,p
 for svc,want in s['service_pids'].items():assert pid(svc)==want,svc
 for rel,want in s['base_hashes'].items():assert digest(pathlib.Path(s['webroot'])/rel)==want,rel

def rollback():
 s=state();assert digest(FRONT) in [s['old_front_hash'],s['new_front_hash']]
 shutil.copy2(BACKUP/'frontend.conf',FRONT);run(['nginx','-t']);run(['systemctl','reload','nginx']);print('ROLLED_BACK')

def activate():
 assert not BACKUP.exists()
 manifest=json.loads((STAGE/'manifest.json').read_text())
 for rel,want in manifest.items():assert digest(STAGE/rel)==want,rel
 roots=set(re.findall(r'root\s+([^;]+);',FRONT.read_text()));assert len(roots)==1
 old=pathlib.Path(next(iter(roots)));assert old.parent==pathlib.Path('/var/www/rmm/releases') and old.is_dir()
 BACKUP.mkdir(mode=0o700);shutil.copy2(FRONT,BACKUP/'frontend.conf')
 prior=json.loads(pathlib.Path('/var/backups/qdt-documentation-word-20261029/state.json').read_text())
 paths=set(prior['stable_hashes'])|{'/opt/rmm-go-trial/service-desk-api','/etc/nginx/sites-enabled/rmm.conf','/etc/caddy/Caddyfile','/var/lib/qdt-rmm/service-desk/service-desk.json','/etc/systemd/system/qdt-document-preview.service'}
 services=set(prior['main_pids'])|{'rmm-service-desk','qdt-document-preview'}
 web=old.parent/RELEASE;assert not web.exists()
 s={'previous_webroot':str(old),'webroot':str(web),'old_front_hash':digest(FRONT),'stable_hashes':{p:digest(p) for p in paths},'service_pids':{svc:pid(svc) for svc in services},'base_hashes':{str(p.relative_to(old)):digest(p) for p in old.rglob('*') if p.is_file() and str(p.relative_to(old))!='service-desk/word-index.html'},'ticket_entry_hash':digest(old/'service-desk/index.html')}
 new=FRONT.read_text().replace(str(old),str(web));assert 'try_files /service-desk/word-index.html' in new
 s['new_front_hash']=hashlib.sha256(new.encode()).hexdigest();(BACKUP/'state.json').write_text(json.dumps(s,indent=2))
 shutil.copytree(old,web,symlinks=True)
 for p in (STAGE/'web/assets').iterdir():
  target=web/'service-desk/assets'/p.name
  if target.exists():assert digest(target)==digest(p),p.name
  else:shutil.copy2(p,target)
 shutil.copy2(STAGE/'web/service-desk/index.html',web/'service-desk/word-index.html')
 stable(s)
 run(['systemd-run','--quiet','--unit='+RELEASE+'-rollback','--on-active=15m','/usr/bin/python3',str(STAGE/'rollout.py'),'rollback'])
 try:
  assert digest(FRONT)==s['old_front_hash'];FRONT.write_text(new);run(['nginx','-t']);run(['systemctl','reload','nginx']);verify(False)
 except BaseException:rollback();raise
 print('ACTIVATED; frontend only, rollback timer pending browser acceptance')

def verify(final=True):
 s=state();stable(s);assert digest(FRONT)==s['new_front_hash']
 for _ in range(20):
  if get('https://rmm.q-dt.de/documentation')==(STAGE/'web/service-desk/index.html').read_bytes():break
  time.sleep(.25)
 else:raise AssertionError('documentation entry did not activate')
 for route in ['tickets','tickets/settings']:assert hashlib.sha256(get('https://rmm.q-dt.de/'+route)).hexdigest()==s['ticket_entry_hash']
 for asset in (STAGE/'web/assets').iterdir():assert get('https://rmm.q-dt.de/service-desk/assets/'+asset.name)==asset.read_bytes()
 get('https://api.q-dt.de/service_desk/articles/preview/',401,method='POST')
 if final:
  result=subprocess.run(['systemctl','stop',RELEASE+'-rollback.timer'],capture_output=True);assert result.returncode in [0,5],result.stderr
  (BACKUP/'VERIFIED').touch();print('VERIFIED; API, services, settings and unrelated assets unchanged')
if __name__=='__main__':{'activate':activate,'verify':verify,'rollback':rollback}[sys.argv[1]]()
