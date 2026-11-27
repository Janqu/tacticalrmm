#!/usr/bin/env bash
set -euo pipefail
release=/var/www/rmm/releases/qdt-live-status-20261106
previous=/var/www/rmm/releases/qdt-windows-directstart-20261104
backup=/var/backups/qdt-live-status-20261106
service=/etc/systemd/system/rmm-go-live-status.service
[ ! -e "$backup" ]
[ ! -e "$release" ]
[ ! -e "$service" ]
if ss -ltnH '( sport = :18089 )' | grep -q .; then exit 1; fi
echo '642560069ba37d2f387da4a20b515491803cbb0de3ead60599cb32fb6d41705c  /var/tmp/qdt-dashboard-live-20261106' | sha256sum -c -
echo 'dc7b4bf8c4eaaad63f45e745ea8f490b096005745b9b663ed1564276a3235b4f  /var/tmp/tools1-patch17-D1zpoUh6.js' | sha256sum -c -
echo '79e651af61685bed6f2dcf50db399b6bc659b1406a0e5944fe9d211ce6db5256  /var/tmp/tools1-patch17-BDLBw-Xj.js' | sha256sum -c -
echo "50857724dcc2aaf6dad3b41b6fec0ba8fc16eebcf68ac3593b2a4483c2c75ce5  $previous/tools1-patch17-D1zpoUh6.js" | sha256sum -c -
echo "4c51e84a2114653a5cd0305094aea3e9678255dda7f7bbd11b04087ca77f161e  $previous/tools1-patch17-BDLBw-Xj.js" | sha256sum -c -
mkdir -m 700 "$backup"
cp -L --preserve=mode,timestamps /etc/nginx/sites-enabled/rmm.conf "$backup/rmm.conf"
cp -L --preserve=mode,timestamps /etc/nginx/sites-enabled/frontend.conf "$backup/frontend.conf"
cat > "$backup/rollback.sh" <<'ROLLBACK'
#!/usr/bin/env bash
set -euo pipefail
cp /var/backups/qdt-live-status-20261106/rmm.conf /etc/nginx/sites-enabled/rmm.conf
cp /var/backups/qdt-live-status-20261106/frontend.conf /etc/nginx/sites-enabled/frontend.conf
nginx -t
systemctl reload nginx
systemctl disable --now rmm-go-live-status.service
ROLLBACK
chmod 700 "$backup/rollback.sh"
# A timed rollback covers interrupted verification after activating the routes.
systemd-run --unit=qdt-live-status-rollback --on-active=12m "$backup/rollback.sh"
trap '"$backup/rollback.sh"' ERR
cp -al "$previous" "$release"
# Replace hardlinks atomically; never modify the previous release's files.
for file in tools1-patch17-D1zpoUh6.js tools1-patch17-BDLBw-Xj.js; do
  install -m 644 "/var/tmp/$file" "$release/$file.next"
  mv -f "$release/$file.next" "$release/$file"
done
install -m 755 /var/tmp/qdt-dashboard-live-20261106 /opt/rmm-go-trial/dashboard-live-20261106
cat > "$service" <<'SERVICE'
[Unit]
Description=QDT dashboard live device status
After=network.target postgresql.service
[Service]
Type=simple
User=tactical
Group=www-data
WorkingDirectory=/rmm/api/tacticalrmm
EnvironmentFile=/root/rmm-go-trial-20260927/api.env
Environment=CORS_ALLOWED_ORIGINS=https://rmm.q-dt.de
ExecStart=/opt/rmm-go-trial/dashboard-live-20261106
Restart=on-failure
RestartSec=3
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=full
ProtectHome=read-only
TimeoutStopSec=15
[Install]
WantedBy=multi-user.target
SERVICE
systemctl daemon-reload
systemctl enable --now rmm-go-live-status.service
for n in {1..10}; do
  if curl -fsS http://127.0.0.1:18089/healthz; then break; fi
  sleep 1
done
[ "$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:18089/ws/dashinfo/)" = 401 ]
[ "$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:18089/agents/)" = 404 ]
python3 - <<'PY'
from pathlib import Path
p=Path('/etc/nginx/sites-enabled/rmm.conf')
s=p.read_text()
assert 'location = /ws/dashinfo/' not in s
anchor='    server_name api.q-dt.de;'
assert s.count(anchor)==1
location='''
    location = /ws/dashinfo/ {
        proxy_pass http://127.0.0.1:18089;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $remote_addr;
        proxy_set_header X-Forwarded-Proto https;
        proxy_read_timeout 90s;
        add_header X-QDT-API go-live-status always;
    }
'''
p.write_text(s.replace(anchor,anchor+'\n'+location))
p=Path('/etc/nginx/sites-enabled/frontend.conf')
s=p.read_text()
old='/var/www/rmm/releases/qdt-windows-directstart-20261104'
assert s.count(old)==7
p.write_text(s.replace(old,'/var/www/rmm/releases/qdt-live-status-20261106'))
PY
nginx -t
systemctl reload nginx
systemctl is-active rmm-go-live-status.service
trap - ERR
