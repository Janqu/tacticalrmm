import hashlib,json,os,pathlib,re,shutil,subprocess,sys,time,urllib.request,urllib.error
RELEASE='qdt-documentation-word-20261029'
STAGE=pathlib.Path('/var/tmp')/RELEASE
BACKUP=pathlib.Path('/var/backups')/RELEASE
FRONT=pathlib.Path('/etc/nginx/sites-enabled/frontend.conf')
BINARY=pathlib.Path('/opt/rmm-go-trial/service-desk-api')
def run(args): subprocess.run(args,check=True)
def digest(p): return hashlib.sha256(pathlib.Path(p).read_bytes()).hexdigest()
def pid(s): return subprocess.check_output(['systemctl','show',s,'-p','MainPID','--value'],text=True).strip()
def get(url,status=200):
 try: response=urllib.request.urlopen(url,timeout=15)
 except urllib.error.HTTPError as e: response=e
 body=response.read();assert response.status==status,(url,response.status);return body
def save(s): (BACKUP/'state.json').write_text(json.dumps(s,indent=2))
def state(): return json.loads((BACKUP/'state.json').read_text())
def rollback():
 s=state()
 assert digest(FRONT) in [s['old_front_hash'],s.get('new_front_hash')]
 assert digest(BINARY) in [s['old_binary_hash'],s['new_binary_hash']]
 shutil.copy2(BACKUP/'frontend.conf',FRONT)
 shutil.copy2(BACKUP/'service-desk-api',str(BINARY)+'.rollback');os.replace(str(BINARY)+'.rollback',BINARY)
 run(['nginx','-t']);run(['systemctl','restart','rmm-service-desk']);run(['systemctl','reload','nginx'])
 print('ROLLED_BACK')
def stable(s):
 for p,want in s['stable_hashes'].items(): assert digest(p)==want,p
 for svc,want in s['main_pids'].items(): assert pid(svc)==want,svc
 for rel,want in s['base_hashes'].items(): assert digest(pathlib.Path(s['webroot'])/rel)==want,rel
def activate():
 assert not BACKUP.exists()
 manifest=json.loads((STAGE/'manifest.json').read_text())
 for rel,want in manifest.items(): assert digest(STAGE/rel)==want,rel
 roots=set(re.findall(r'root\s+([^;]+);',FRONT.read_text()));assert len(roots)==1
 old=pathlib.Path(next(iter(roots)));assert old.name=='qdt-installer30-20261029-v3'
 BACKUP.mkdir(mode=0o700)
 for src,name in [(FRONT,'frontend.conf'),(BINARY,'service-desk-api')]:shutil.copy2(src,BACKUP/name)
 prior=json.loads(pathlib.Path('/var/backups/qdt-service-desk-20261029-providers/state.json').read_text())
 s={'previous_webroot':str(old),'webroot':str(old.parent/RELEASE),'old_front_hash':digest(FRONT),'old_binary_hash':digest(BINARY),'new_binary_hash':digest(STAGE/'service-desk-api'),'stable_hashes':{p:digest(p) for p in prior['stable_hashes']},'main_pids':{svc:pid(svc) for svc in prior['main_pids']}}
 for p in ['/etc/nginx/sites-enabled/rmm.conf','/etc/caddy/Caddyfile','/var/lib/qdt-rmm/service-desk/service-desk.json']:s['stable_hashes'][p]=digest(p)
 s['base_hashes']={str(p.relative_to(old)):digest(p) for p in old.rglob('*') if p.is_file() and not str(p.relative_to(old)).startswith('service-desk/')}
 save(s)
 with open(BACKUP/'service-desk.dump','wb') as out:
  subprocess.run(['runuser','-u','postgres','--','pg_dump','-Fc','--no-owner','--no-acl','-t','public.go_service_*','-d','tacticalrmm'],stdout=out,check=True)
 os.chmod(BACKUP/'service-desk.dump',0o600)
 subprocess.run(['pg_restore','--list',str(BACKUP/'service-desk.dump')],check=True,stdout=subprocess.DEVNULL)
 web=pathlib.Path(s['webroot']);assert not web.exists();shutil.copytree(old,web,symlinks=True)
 shutil.copy2(STAGE/'web/service-desk/index.html',web/'service-desk/word-index.html')
 s['ticket_entry_hash']=digest(old/'service-desk/index.html')
 for p in (STAGE/'web/assets').iterdir():shutil.copy2(p,web/'service-desk/assets'/p.name)
 new=FRONT.read_text().replace(str(old),str(web))
 new,count=re.subn(r'(location = /documentation \{[^}]*?)try_files /service-desk/index.html',r'\1try_files /service-desk/word-index.html',new);assert count==1
 s['new_front_hash']=hashlib.sha256(new.encode()).hexdigest();save(s)
 stable(s)
 run(['systemd-run','--quiet','--unit='+RELEASE+'-rollback','--on-active=15m','/usr/bin/python3',str(STAGE/'rollout.py'),'rollback'])
 try:
  sql="BEGIN; SET LOCAL lock_timeout='5s'; SET LOCAL statement_timeout='60s';\n"+(STAGE/'064_documentation_word.sql').read_text()+"\nCOMMIT;"
  subprocess.run(['runuser','-u','postgres','--','psql','-X','-v','ON_ERROR_STOP=1','-d','tacticalrmm'],input=sql,text=True,check=True)
  env={}
  for line in pathlib.Path('/root/rmm-go-trial-20260927/api.env').read_text().splitlines():
   if '=' in line and not line.lstrip().startswith('#'):
    key,value=line.split('=',1);env[key]=value.strip().strip(chr(34)).strip(chr(39))
  from urllib.parse import urlparse
  role=urlparse(env['DATABASE_URL']).username;assert re.fullmatch(r'[a-z_][a-z0-9_]*',role)
  grant='GRANT SELECT,INSERT ON TABLE go_service_article_revision TO "'+role+'";'
  subprocess.run(['runuser','-u','postgres','--','psql','-X','-v','ON_ERROR_STOP=1','-d','tacticalrmm'],input=grant,text=True,check=True)
  shutil.copy2(STAGE/'service-desk-api' ,str(BINARY)+'.new');os.chmod(str(BINARY)+'.new',0o755);os.replace(str(BINARY)+'.new',BINARY)
  run(['systemctl','restart','rmm-service-desk'])
  for i in range(30):
   try: assert json.loads(get('http://127.0.0.1:18085/health/'))['status']=='ok';break
   except Exception:time.sleep(.2)
  else:raise RuntimeError('health check failed')
  FRONT.write_text(new);run(['nginx','-t']);run(['systemctl','reload','nginx'])
  verify(False)
 except BaseException:rollback();raise
 print('ACTIVATED; rollback timer active pending browser acceptance')
def verify(final=True):
 s=state();stable(s)
 assert digest(FRONT)==s['new_front_hash'] and digest(BINARY)==s['new_binary_hash']
 for _ in range(20):
  if get('https://rmm.q-dt.de/documentation')==(STAGE/'web/service-desk/index.html').read_bytes():break
  time.sleep(.25)
 else:raise AssertionError('documentation entry did not activate')
 for route in ['tickets','tickets/settings']:assert hashlib.sha256(get('https://rmm.q-dt.de/'+route)).hexdigest()==s['ticket_entry_hash']
 for asset in (STAGE/'web/assets').iterdir():assert get('https://rmm.q-dt.de/service-desk/assets/'+asset.name)==asset.read_bytes()
 get('https://api.q-dt.de/service_desk/articles/',401)
 if final:
  run(['systemctl','stop',RELEASE+'-rollback.timer']);(BACKUP/'VERIFIED').touch();print('VERIFIED; unrelated assets, settings, API config and main services unchanged')
def retry():
 s=state();stable(s)
 assert digest(FRONT)==s['old_front_hash'] and digest(BINARY)==s['old_binary_hash']
 assert digest(STAGE/'service-desk-api')==s['new_binary_hash']
 new=(BACKUP/'frontend.conf').read_text().replace(s['previous_webroot'],s['webroot'])
 new,count=re.subn(r'(location = /documentation \{[^}]*?)try_files /service-desk/index.html',r'\1try_files /service-desk/word-index.html',new);assert count==1
 assert hashlib.sha256(new.encode()).hexdigest()==s['new_front_hash']
 run(['systemctl','restart',RELEASE+'-rollback.timer'])
 try:
  shutil.copy2(STAGE/'service-desk-api',str(BINARY)+'.new');os.chmod(str(BINARY)+'.new',0o755);os.replace(str(BINARY)+'.new',BINARY)
  run(['systemctl','restart','rmm-service-desk'])
  for _ in range(30):
   try:assert json.loads(get('http://127.0.0.1:18085/health/'))['status']=='ok';break
   except Exception:time.sleep(.2)
  else:raise RuntimeError('health check failed')
  FRONT.write_text(new);run(['nginx','-t']);run(['systemctl','reload','nginx']);verify(False)
 except BaseException:rollback();raise
 print('ACTIVATED; browser acceptance pending')

if __name__=='__main__': {'activate':activate,'verify':verify,'rollback':rollback,'retry':retry}[sys.argv[1]]()
