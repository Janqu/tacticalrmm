#!/bin/bash
set -euo pipefail
umask 077
[[ $EUID == 0 && $# == 0 ]] || exit 2
audit=/opt/rmm-go-trial/python-retirement-20261028
[[ -f $audit/backup.path && -f $audit/python-stop.epoch ]]
[[ $(systemctl show qdt-python-retirement-restore -p Result --value) == success ]]
[[ $(systemctl show qdt-python-retirement-restore -p ActiveState --value) == inactive ]]
for unit in rmm-go-trial rmm-go-callbacks nginx; do
  systemctl is-active --quiet "$unit"
done
nginx -T >"$audit/nginx.native.conf" 2>/dev/null
! grep -q 'uwsgi_pass' "$audit/nginx.native.conf"
for unit in rmm daphne celery celerybeat trmm-staging-django; do
  [[ $(systemctl show "$unit" -p ActiveState --value) == inactive ]]
done
[[ $(redis-cli --raw HLEN unacked) == 0 && $(redis-cli --raw ZCARD unacked_index) == 0 ]]
queue=qdt:retired:celery:20261028
if [[ $(redis-cli --raw EXISTS celery) == 1 ]]; then
  redis-cli --raw LLEN celery >"$audit/celery-archived.count"
  [[ $(redis-cli --raw RENAMENX celery "$queue") == 1 ]]
fi
printf '%s\n' "$queue" >"$audit/celery-archive.key"
install -d -m 0700 "$audit/retired-units"
for unit in rmm daphne celery celerybeat trmm-staging-django; do
  source="/etc/systemd/system/$unit.service"
  if [[ -f $source && ! -L $source ]]; then
    [[ ! -e $audit/retired-units/$unit.service ]]
    mv "$source" "$audit/retired-units/"
  fi
done
systemctl mask rmm daphne celery celerybeat trmm-staging-django
systemctl daemon-reload
for name in update install restore; do
  source="/rmm/$name.sh"
  if [[ -f $source ]] && ! head -n 8 "$source" | grep -q 'Go RMM is installed'; then
    [[ ! -e $audit/$name.sh.before ]]
    cp -a "$source" "$audit/$name.sh.before"
    sed -i '2i\
if [ -f /etc/systemd/system/rmm-go-trial.service ]; then\
  echo "Go RMM is installed; this legacy Python operation is retired. Use the native server operations runbook." >&2\
  exit 1\
fi\
' "$source"
    bash -n "$source"
  fi
done
if [[ -d /rmm/api/env && ! -L /rmm/api/env ]]; then
  [[ ! -e $audit/python-venv ]]
  mv /rmm/api/env "$audit/python-venv"
fi
[[ ! -e /rmm/api/env ]]
date -u +%s >"$audit/retired.epoch"
echo 'RMM Python runtime retired; venv, units and queue preserved for rollback.'
