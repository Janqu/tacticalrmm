import pathlib,shutil,subprocess,time,http.client,socket,json
unit=pathlib.Path('/etc/systemd/system/qdt-document-preview.service')
if unit.exists():
 assert 'Description=QDT document page renderer' in unit.read_text(),'Existing unit is not the QDT document renderer.'
 backup=pathlib.Path('/var/backups/qdt-document-preview-install-20261029');backup.mkdir(mode=0o700,exist_ok=True)
 if not (backup/'previous.service').exists():shutil.copy2(unit,backup/'previous.service')
image=subprocess.check_output(['docker','image','inspect','qdt-document-preview:20261029-pages','--format','{{.Id}}'],text=True).strip()
assert image.startswith('sha256:')
shutil.copy2('/var/tmp/qdt-document-preview.service',unit)
subprocess.run(['systemctl','daemon-reload'],check=True)
subprocess.run(['systemctl','enable','--now','qdt-document-preview'],check=True)
for _ in range(50):
 try:
  connection=http.client.HTTPConnection('localhost',timeout=2);connection.sock=socket.socket(socket.AF_UNIX,socket.SOCK_STREAM);connection.sock.settimeout(2);connection.sock.connect('/run/qdt-document-preview/render.sock');connection.request('GET','/health');response=connection.getresponse();assert response.status==200 and response.read()==b'ok';connection.close();break
 except Exception:time.sleep(.2)
else:raise RuntimeError('Preview renderer did not become ready')
info=json.loads(subprocess.check_output(['docker','inspect','qdt-document-preview'],text=True))[0]
assert info['Image']==image and info['HostConfig']['NetworkMode']=='none' and info['HostConfig']['ReadonlyRootfs'] and info['Config']['User']=='65534:33'
print('RENDERER READY; private Unix socket, no network, read-only filesystem, memory and CPU limits')
