"""Account preference release; preserves main services and existing user data."""
import hashlib,json,os,pathlib,re,shutil,subprocess,sys,time,urllib.request,urllib.error
RELEASE='qdt-service-desk-20261030-account-views'
STAGE=pathlib.Path('/var/tmp')/RELEASE
BACKUP=pathlib.Path('/var/backups')/RELEASE
FRONT=pathlib.Path('/etc/nginx/sites-enabled/frontend.conf')
BINARY=pathlib.Path('/opt/rmm-go-trial/service-desk-api')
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
 old=pathlib.Path(next(iter(roots)));assert old.name=='qdt-service-desk-20261030-named-views'
 assert digest(BINARY)=='1e533f2f057ae5dd5cd4534063a9862ebe9f78c976435cebc88f8382bf1d336d'
 BACKUP.mkdir(mode=0o700);shutil.copy2(FRONT,BACKUP/'frontend.conf')
 prior=json.loads(pathlib.Path('/var/backups/qdt-service-desk-20261030-named-views/state.json').read_text())
 paths=set(prior['stable_hashes'])|{'/opt/rmm-go-trial/service-desk-api','/etc/nginx/sites-enabled/rmm.conf','/etc/caddy/Caddyfile','/var/lib/qdt-rmm/service-desk/service-desk.json'}
 paths.discard(str(BINARY))
 services=set(prior['main_pids'])-{'rmm-service-desk'}
 s={'previous_webroot':str(old),'webroot':str(old.parent/RELEASE),'old_binary_hash':digest(BINARY),'new_binary_hash':digest(STAGE/'service-desk-api'),'old_front_hash':digest(FRONT),'stable_hashes':{p:digest(p) for p in paths},'main_pids':{svc:pid(svc) for svc in services},'base_hashes':{str(p.relative_to(old)):digest(p) for p in old.rglob('*') if p.is_file() and p!=old/'service-desk/index.html'}}
 assert all(value!='0' for value in s['main_pids'].values());save(s);shutil.copy2(BINARY,BACKUP/'service-desk-api')
 with open(BACKUP/'service-desk.dump','wb') as out:subprocess.run(['runuser','-u','postgres','--','pg_dump','-Fc','--no-owner','--no-acl','-t','public.go_service_*','-d','tacticalrmm'],stdout=out,check=True)
 os.chmod(BACKUP/'service-desk.dump',0o600);subprocess.run(['pg_restore','--list',str(BACKUP/'service-desk.dump')],stdout=subprocess.DEVNULL,check=True);(BACKUP/'BACKUP_READY').touch();print('BACKUP_READY')
def rollback():
 s=state();assert digest(FRONT) in [s['old_front_hash'],s.get('new_front_hash')]
 assert digest(BINARY) in [s['old_binary_hash'],s['new_binary_hash']]
 shutil.copy2(BACKUP/'service-desk-api',str(BINARY)+'.rollback');os.replace(str(BINARY)+'.rollback',BINARY);run(['systemctl','restart','rmm-service-desk'])
 shutil.copy2(BACKUP/'frontend.conf',FRONT);run(['nginx','-t']);run(['systemctl','reload','nginx']);(BACKUP/'ROLLED_BACK').touch();print('ROLLED_BACK')
def activate():
 assert (BACKUP/'BACKUP_READY').exists() and not (BACKUP/'ACTIVATED').exists()
 s=state();stable(s);assert digest(FRONT)==s['old_front_hash'] and digest(BINARY)==s['old_binary_hash'];old,web=pathlib.Path(s['previous_webroot']),pathlib.Path(s['webroot']);assert not web.exists();shutil.copytree(old,web,symlinks=True)
 for rel,want in s['base_hashes'].items():assert digest(web/rel)==want,rel
 shutil.copy2(STAGE/'web/service-desk/index.html',web/'service-desk/index.html')
 for asset in (STAGE/'web/assets').iterdir():
  target=web/'service-desk/assets'/asset.name
  if target.exists():assert digest(target)==digest(asset),'existing asset collision'
  shutil.copy2(asset,target)
 new=(BACKUP/'frontend.conf').read_text().replace(str(old),str(web));s['new_front_hash']=hashlib.sha256(new.encode()).hexdigest();save(s)
 run(['systemd-run','--quiet','--unit='+RELEASE+'-rollback','--on-active=15m','/usr/bin/python3',str(STAGE/'rollout.py'),'rollback'])
 try:
  sql="BEGIN; SET LOCAL lock_timeout='5s'; SET LOCAL statement_timeout='60s';\n"+(STAGE/'066_service_desk_saved_views.sql').read_text()+"\nCOMMIT;"
  subprocess.run(['runuser','-u','postgres','--','psql','-X','-v','ON_ERROR_STOP=1','-d','tacticalrmm'],input=sql,text=True,check=True,stdout=subprocess.DEVNULL)
  role_script="""import pathlib,re;from urllib.parse import urlparse
values={}
for line in pathlib.Path('/root/rmm-go-trial-20260927/api.env').read_text().splitlines():
 if '=' in line and not line.lstrip().startswith('#'):
  k,v=line.split('=',1);values[k]=v.strip().strip(chr(34)).strip(chr(39))
role=urlparse(values['DATABASE_URL']).username
assert re.fullmatch(r'[a-z_][a-z0-9_]*',role)
print(role)
"""
  role=subprocess.check_output(['python3','-c',role_script],text=True).strip();assert re.fullmatch(r'[a-z_][a-z0-9_]*',role)
  subprocess.run(['runuser','-u','postgres','--','psql','-X','-v','ON_ERROR_STOP=1','-d','tacticalrmm'],input='GRANT SELECT,INSERT,UPDATE,DELETE ON TABLE go_service_saved_views TO "'+role+'";',text=True,check=True,stdout=subprocess.DEVNULL)
  shutil.copy2(STAGE/'service-desk-api',str(BINARY)+'.new');os.chmod(str(BINARY)+'.new',0o755);os.replace(str(BINARY)+'.new',BINARY);run(['systemctl','restart','rmm-service-desk'])
  for _ in range(40):
   try:
    assert json.loads(get('http://127.0.0.1:18085/health/'))['status']=='ok';break
   except (OSError,AssertionError):time.sleep(.2)
  else:raise RuntimeError('service-desk health failed')
  FRONT.write_text(new);run(['nginx','-t']);run(['systemctl','reload','nginx']);stable(s);(BACKUP/'ACTIVATED').touch();print('ACTIVATED; rollback armed')
 except BaseException:
  rollback();subprocess.run(['systemctl','stop',RELEASE+'-rollback.timer']);raise
def verify():
 s=state();stable(s);assert digest(BINARY)==s['new_binary_hash'];assert digest(FRONT)==s['new_front_hash'];web=pathlib.Path(s['webroot'])
 for rel,want in s['base_hashes'].items():assert digest(web/rel)==want,rel
 for route in ['tickets','tickets/settings']:assert get('https://rmm.q-dt.de/'+route)==(STAGE/'web/service-desk/index.html').read_bytes()
 assert get('https://rmm.q-dt.de/documentation')==(pathlib.Path(s['previous_webroot'])/'service-desk/word-index.html').read_bytes()
 for asset in (STAGE/'web/assets').iterdir():assert get('https://rmm.q-dt.de/service-desk/assets/'+asset.name)==asset.read_bytes()
 for method in ['GET','PUT']:
  request=urllib.request.Request('https://api.q-dt.de/service_desk/saved-views/',method=method,data=b'{}' if method=='PUT' else None)
  try:urllib.request.urlopen(request,timeout=15);raise AssertionError('anonymous access')
  except urllib.error.HTTPError as e:assert e.code==401
 try:urllib.request.urlopen('https://portal.q-dt.de/service_desk/saved-views/',timeout=15);raise AssertionError('portal exposure')
 except urllib.error.HTTPError as e:assert e.code==404
 proof=json.loads((BACKUP/'browser-acceptance.json').read_text())
 for key in ['authenticated_session','account_storage_verified','second_session_verified','conflicts_verified','legacy_import_verified','documentation_preserved','no_customer_mutations']:assert proof[key],key
 run(['systemctl','stop',RELEASE+'-rollback.timer']);(BACKUP/'VERIFIED').touch();print('VERIFIED; main binaries, main processes, server settings and unrelated frontend assets unchanged; account views retained on rollback')
if __name__=='__main__':{'prepare':prepare,'activate':activate,'rollback':rollback,'verify':verify}[sys.argv[1]]()
