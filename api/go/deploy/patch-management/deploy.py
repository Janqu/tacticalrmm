"""Add the isolated patch API/UI to the active production release, with rollback."""
from pathlib import Path,PurePosixPath
import hashlib,json,os,re,shlex,shutil,subprocess,sys,tarfile,time,urllib.request,urllib.error,urllib.parse
from bridge import patch_manual_action

STAGE=Path('/var/tmp/qdt-patch-release-20261028')
def digest(path):return hashlib.sha256(Path(path).read_bytes()).hexdigest()
def run(args,**kw):return subprocess.run(args,check=True,capture_output=True,**kw)
def env_file(path):
 result={}
 for line in Path(path).read_text().splitlines():
  if '=' in line and not line.lstrip().startswith('#'):
   key,value=line.split('=',1);parts=shlex.split(value);result[key]=parts[0] if parts else ''
 return result
def fetch(url):
 with urllib.request.urlopen(url,timeout=30) as response:return response.read()
def status(url):
 try:
  with urllib.request.urlopen(url,timeout=10) as response:return response.status
 except urllib.error.HTTPError as error:return error.code

def deploy(reuse_backup=None):
 os.umask(0o077)
 expected={'patch-api':'1da83feaf0b94b4bb6b5d110991a7d73da41b09d533fef8e4cc0d36d74f66b4c','patch-ui.tar.gz':'1345b1dbfc6f1d04bdc64451af5d35c7e90a310e24d5ef711a0d6392bf1ca23c'}
 for name,sha in expected.items():assert digest(STAGE/name)==sha,'Changed staged artifact: '+name
 front=Path('/etc/nginx/sites-enabled/frontend.conf');api_conf=Path('/etc/nginx/sites-enabled/rmm.conf')
 before_front=front.read_text();before_api=api_conf.read_text()
 roots=set(re.findall(r'root (/var/www/rmm/releases/[^;]+);',before_front));assert len(roots)==1
 old=Path(roots.pop());assert old.is_dir()
 api_origin=re.search(r'PROD_URL\s*:\s*"(https://[^"\s]+)"',(old/'env-config.js').read_text()).group(1).rstrip('/')
 assert 'location ^~ /patch-management/' not in before_front and 'go-patch-transactions' not in before_api
 unit=Path('/etc/systemd/system/rmm-go-patches.service');binary=Path('/opt/rmm-go-trial/patch-api-qdt17')
 if unit.exists() or binary.exists():
  assert unit.exists() and binary.exists() and digest(binary)==expected['patch-api'],'Unexpected existing patch service'
  assert 'Description=QDT scoped patch transaction API' in unit.read_text()
  assert subprocess.run(['systemctl','is-active','--quiet','rmm-go-patches']).returncode!=0,'Patch API is already active'
 tag='qdt-patches-20261028-'+str(time.time_ns()//1000000)
 backup=Path('/var/backups')/tag;backup.mkdir(mode=0o700)
 release=old.parent/tag;shutil.copytree(old,release,symlinks=True)
 (backup/'frontend.conf').write_text(before_front);(backup/'rmm.conf').write_text(before_api)
 main_scripts=list(old.glob('*.js'));mapping={p.name:'patch17-'+p.name for p in main_scripts}
 matcher=re.compile('|'.join(re.escape(name) for name in sorted(mapping,key=len,reverse=True)))
 originals={p.name:p.read_text() for p in main_scripts}
 targets=[name for name,text in originals.items() if '"/winupdate"' in text and 'Install Approved Updates' in text]
 assert len(targets)==1,'Manual patch caller is ambiguous'
 for name,text in originals.items():
  if name==targets[0]:text=patch_manual_action(text)
  (release/mapping[name]).write_text(matcher.sub(lambda match:mapping[match.group()],text))
 index=old/'index.html';(release/'index.html').write_text(matcher.sub(lambda match:mapping[match.group()],index.read_text()))
 dest=release/'patch-management-assets';dest.mkdir()
 with tarfile.open(STAGE/'patch-ui.tar.gz','r:gz') as archive:
  for member in archive.getmembers():
   relative=PurePosixPath(member.name);assert not relative.is_absolute() and '..' not in relative.parts
   assert member.isfile() or member.isdir()
   target=dest/str(relative)
   if member.isdir():target.mkdir(parents=True,exist_ok=True);target.chmod(0o755)
   else:
    target.parent.mkdir(parents=True,exist_ok=True);target.write_bytes(archive.extractfile(member).read());target.chmod(0o644)
 assert (dest/'index.html').exists()
 for file in release.rglob('*'):
  if file.is_file():file.chmod(0o644)
  elif file.is_dir():file.chmod(0o755)
 release.chmod(0o755)
 for file in old.rglob('*'):
  if file.is_file() and file!=index:assert digest(file)==digest(release/file.relative_to(old)),'Existing asset changed'
 location='''    location ^~ /patch-management/ {
        root NEWROOT;
        try_files /patch-management-assets/index.html =404;
        add_header Cache-Control "no-store";
    }
'''.replace('NEWROOT',str(release))
 assert before_front.count('    location / {\n')==1
 after_front=before_front.replace(str(old),str(release)).replace('    location / {\n',location+'    location / {\n',1)
 api_location='''    location ~ "^/agents/[A-Za-z0-9_-]{21,200}/(patch-inventory/|software-inventory/|patch-runs/([a-f0-9]{32}/(approve/|reconcile/)?)?)$" {
        proxy_pass http://127.0.0.1:18087;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Forwarded-Proto https;
        proxy_read_timeout 300s;
        proxy_send_timeout 300s;
        add_header X-QDT-API go-patch-transactions always;
    }
'''
 anchor='    # Scoped agent installer API; background workers remain in the primary API.'
 assert before_api.count(anchor)==1
 after_api=before_api.replace(anchor,api_location+'\n'+anchor,1)
 env=env_file('/root/rmm-go-trial-20260927/api.env');url=urllib.parse.urlsplit(env['DATABASE_URL']);database=url.path.lstrip('/');dbuser=urllib.parse.unquote(url.username)
 psql=['runuser','-u','postgres','--','psql','-X','-At','-v','ON_ERROR_STOP=1','-d',database]
 assert run(psql+['-c',"SELECT count(*) FROM information_schema.columns WHERE table_name='knox_authtoken' AND column_name='setup_only'"]).stdout.strip()==b'0','Production authentication schema changed'
 size=int(run(psql+['-c','SELECT pg_database_size(current_database())']).stdout)
 assert shutil.disk_usage('/var/backups').free > size+1024**3,'Insufficient backup space'
 if reuse_backup:
  original=Path(reuse_backup)
  assert original.parent==Path('/var/backups') and re.fullmatch(r'qdt-patches-20261028-[0-9]+',original.name)
  assert (original/'rollback.sh').is_file() and not original.is_symlink(),'Original backup was not completed'
  dump=original/'database.dump'
  (backup/'database-backup-reference.txt').write_text(str(dump)+'\n')
 else:
  dump=backup/'database.dump'
  with dump.open('wb') as out:
   subprocess.run(['runuser','-u','postgres','--','pg_dump','-Fc','-Z1','-d',database],stdout=out,check=True)
 run(['pg_restore','--list',str(dump)]);print('BACKUP_VERIFIED',str(dump),flush=True)
 sql='BEGIN; SET LOCAL lock_timeout=\'5s\'; SET LOCAL statement_timeout=\'30s\';\n'+(STAGE/'053_patch_transactions.sql').read_text()+'\nGRANT SELECT,INSERT,UPDATE,DELETE ON qdt_patch_run TO "'+dbuser.replace('"','""')+'";\nCOMMIT;'
 run(psql,input=sql.encode());print('MIGRATION_APPLIED',flush=True)
 binary.write_bytes((STAGE/'patch-api').read_bytes());binary.chmod(0o755)
 flags=Path('/etc/rmm-go-patches.env')
 flags.write_text('LISTEN_ADDR=127.0.0.1:18087\nQDT_BACKGROUND_WORKERS_ENABLED=false\nAGENT_TELEMETRY=false\nNATS_AUTH_CONFIG=\nQDT_AGENT_RECOVERIES_ENABLED=false\nQDT_AGENT_REMOVALS_ENABLED=false\nQDT_REMOTE_PROXY_ENABLED=false\n');flags.chmod(0o644)
 unit.write_text('''[Unit]
Description=QDT scoped patch transaction API
After=network.target postgresql.service redis-server.service
[Service]
Type=simple
User=tactical
Group=www-data
SupplementaryGroups=tactical
WorkingDirectory=/rmm/api/tacticalrmm
EnvironmentFile=/root/rmm-go-trial-20260927/api.env
EnvironmentFile=/etc/rmm-go-trial-agent-release.env
EnvironmentFile=/etc/rmm-go-installer.env
EnvironmentFile=/etc/rmm-go-patches.env
ExecStart=/opt/rmm-go-trial/patch-api-qdt17
Restart=on-failure
RestartSec=3
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=full
ProtectHome=read-only
TimeoutStopSec=25
[Install]
WantedBy=multi-user.target
''');unit.chmod(0o644)
 rollback=backup/'rollback.sh'
 rollback.write_text('#!/bin/sh\nset -eu\ncp '+str(backup/'frontend.conf')+' '+str(front)+'\ncp '+str(backup/'rmm.conf')+' '+str(api_conf)+'\nnginx -t\nsystemctl reload nginx\nsystemctl disable --now rmm-go-patches.service\n# Additive migration and reports are retained. Agent channel is rolled back separately.\n');rollback.chmod(0o700)
 switched=False
 try:
  run(['systemctl','daemon-reload']);run(['systemctl','enable','--now','rmm-go-patches.service'])
  for attempt in range(30):
   try:
    if status('http://127.0.0.1:18087/')==200:break
   except Exception:pass
   if attempt==29:raise RuntimeError('Patch API did not start')
   time.sleep(.5)
  probe='/agents/123456789012345678901/patch-runs/'
  assert status('http://127.0.0.1:18087'+probe)==401
  assert status('http://127.0.0.1:18087/accounts/')==404
  assert front.read_text()==before_front and api_conf.read_text()==before_api,'Production configuration changed during preparation'
  front.write_text(after_front);front.chmod(0o644);api_conf.write_text(after_api);api_conf.chmod(0o644);switched=True
  run(['nginx','-t']);run(['systemctl','reload','nginx'])
  for attempt in range(30):
   if hashlib.sha256(fetch('https://rmm.q-dt.de/')).hexdigest()==digest(release/'index.html'):break
   if attempt==29:raise RuntimeError('Public frontend did not switch')
   time.sleep(.25)
  assert fetch('https://rmm.q-dt.de/patch-management/__deployment_probe__')==(dest/'index.html').read_bytes()
  assert status(api_origin+probe)==401
  for file in dest.rglob('*'):
   if file.is_file():assert hashlib.sha256(fetch('https://rmm.q-dt.de/patch-management-assets/'+str(file.relative_to(dest)))).hexdigest()==digest(file),'Public patch asset differs'
  assert fetch('https://rmm.q-dt.de/env-config.js')==(old/'env-config.js').read_bytes()
  for path,file in [('tickets','service-desk/index.html'),('documentation','service-desk/index.html')]:assert fetch('https://rmm.q-dt.de/'+path)==(old/file).read_bytes()
  run(['systemctl','is-active','rmm-go-patches','rmm-go-trial','rmm-go-installer','nginx'])
  result={'release':str(release),'backup':str(backup),'previous':str(old),'modified_manual_module':targets[0],'renamed_modules':len(mapping),'api_sha256':digest(binary),'migration':'053','state':'deployed'}
  (backup/'manifest.json').write_text(json.dumps(result,indent=2));(backup/'VERIFIED').write_text('Patch API and public assets verified; existing frontend assets preserved.\n')
  print(json.dumps(result),flush=True)
 except BaseException:
  if switched and front.read_text()==after_front and api_conf.read_text()==after_api:
   subprocess.run([str(rollback)],check=False)
  else:subprocess.run(['systemctl','stop','rmm-go-patches'],check=False)
  raise

if __name__=='__main__':deploy(sys.argv[1] if len(sys.argv)==2 else None)
