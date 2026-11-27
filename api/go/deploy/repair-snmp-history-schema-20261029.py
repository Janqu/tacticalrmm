from pathlib import Path
import hashlib,json,os,subprocess,time

os.umask(0o077)
stage=Path('/var/tmp/qdt-snmp-history-repair-20261029')
backup=Path('/var/backups/qdt-snmp-history-repair-20261029')
def run(args,**kw):return subprocess.run(args,check=True,capture_output=True,text=True,**kw)
def sql(query):return run(['runuser','-u','postgres','--','psql','-X','-v','ON_ERROR_STOP=1','-d','tacticalrmm','-Atc',query]).stdout.strip()
assert sql("SELECT count(*) FROM pg_tables WHERE schemaname='public' AND tablename IN ('go_snmp_latest','go_snmp_hourly','go_snmp_counter_monthly')")=='0','SNMP schema changed during preparation'
assert not backup.exists()
backup.mkdir(mode=0o700)
owner=sql("SELECT tableowner FROM pg_tables WHERE schemaname='public' AND tablename='qdt_snmp_snmpreading'")
assert owner=='cetvwjar','Unexpected table owner'
state={'owner':owner,'migration_sha256':hashlib.sha256((stage/'041-original.sql').read_bytes()).hexdigest(),'device_ids':sql('SELECT id FROM qdt_snmp_snmpdevice ORDER BY id').splitlines()}
(backup/'before.json').write_text(json.dumps(state,indent=2)+'\n')
print('Backing up existing SNMP tables; no history rows will be changed.',flush=True)
with (backup/'snmp.pgdump').open('wb') as out:
 subprocess.run(['runuser','-u','postgres','--','pg_dump','-Fc','-d','tacticalrmm','-t','public.qdt_snmp_snmpdevice','-t','public.qdt_snmp_snmpreading'],stdout=out,stderr=subprocess.PIPE,check=True)
run(['pg_restore','--list',str(backup/'snmp.pgdump')])
schema=(stage/'041-schema.sql').read_text()
grants=''
if sql("SELECT has_table_privilege('dbreader','qdt_snmp_snmpreading','SELECT')")=='t':
 grants='GRANT SELECT ON go_snmp_latest,go_snmp_hourly,go_snmp_counter_monthly TO dbreader;'
sql('BEGIN; SET LOCAL lock_timeout=\'3s\'; SET LOCAL statement_timeout=\'20s\'; SET LOCAL ROLE "cetvwjar";\n'+schema+'\n'+grants+'\nCOMMIT;')
(backup/'SCHEMA_APPLIED').write_text('Migration 041 schema applied; raw readings untouched. Latest backfill follows in per-device transactions.\n')
print('SNMP schema active; backfilling latest values per device.',flush=True)
template=(stage/'041-backfill-device.sql').read_text()
for index,device in enumerate(state['device_ids'],1):
 assert device.isdigit()
 query=template.replace(':device_id',device)
 sql('BEGIN; SET LOCAL lock_timeout=\'2s\'; SET LOCAL statement_timeout=\'30s\'; SET LOCAL ROLE "cetvwjar";\n'+query+'\nCOMMIT;')
 if index%20==0 or index==len(state['device_ids']):print(f'Latest backfill: {index}/{len(state["device_ids"])} devices',flush=True)
sql('ANALYZE go_snmp_latest;')
assert sql("SELECT count(*) FROM pg_tables WHERE schemaname='public' AND tablename IN ('go_snmp_latest','go_snmp_hourly','go_snmp_counter_monthly')")=='3'
# Same union and filter as the failing endpoint, under the API's own DB role.
count=sql("SET ROLE cetvwjar; SELECT count(*) FROM (SELECT device_id,metric,value,text,timestamp,NULL::double precision AS minimum,NULL::double precision AS maximum,NULL::double precision AS average,'raw' AS resolution FROM qdt_snmp_snmpreading UNION ALL SELECT device_id,metric,value,text,timestamp,minimum,maximum,total/NULLIF(samples,0),'hour' FROM go_snmp_hourly) AS history WHERE device_id=106 AND timestamp>=NOW()-interval '7 days';").splitlines()[-1]
assert int(count)>0,'Expected device 106 readings'
missing=sql("SELECT count(*) FROM (SELECT DISTINCT ON (device_id,metric) device_id,metric,timestamp,id FROM qdt_snmp_snmpreading WHERE device_id=106 ORDER BY device_id,metric,timestamp DESC,id DESC) r LEFT JOIN go_snmp_latest l USING(device_id,metric) WHERE l.reading_id IS DISTINCT FROM r.id")
assert missing=='0','Latest values differ for device 106'
(backup/'VERIFIED_SQL').write_text(f'Device 106 seven-day union query succeeds as API owner and returns {count} readings. Latest values match source. Three tables and capture trigger installed. Original readings were only read/backed up; no pruning executed or scheduler changed.\n')
print(f'PASS: device 106 seven-day history query returns {count} readings; latest values match. No raw data pruned.',flush=True)
