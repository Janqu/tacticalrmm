#!/bin/bash
set -euo pipefail
umask 077
[[ $EUID == 0 ]] || { echo 'Run as root.' >&2; exit 1; }
[[ $# == 0 ]] || { echo 'Usage: server-backup.sh' >&2; exit 2; }
exec 9>/run/lock/qdt-rmm-server-backup.lock
flock -n 9 || { echo 'A server backup is already running.' >&2; exit 1; }
install -d -m 0700 /rmmbackups/native
# Backups share the database disk: keep this many complete backups and
# require room for one more (size of the newest plus 10 GiB reserve).
keep=${QDT_SERVER_BACKUP_KEEP:-2}
[[ $keep =~ ^[1-9][0-9]*$ ]] || { echo 'QDT_SERVER_BACKUP_KEEP must be a positive integer.' >&2; exit 2; }
latest=$(find /rmmbackups/native -mindepth 1 -maxdepth 1 -type d -name '20*Z' | sort | tail -n 1)
needed_kb=10485760
[[ -z $latest ]] || needed_kb=$((needed_kb + $(du -sk "$latest" | cut -f1)))
available_kb=$(df -Pk /rmmbackups/native | awk 'NR == 2 {print $4}')
[[ $available_kb -ge $needed_kb ]] || { echo "Backup needs $((needed_kb / 1048576)) GiB free, $((available_kb / 1048576)) GiB available; keep database disk space reserved." >&2; exit 1; }
stage=$(mktemp -d /rmmbackups/native/.pending.XXXXXXXX)
# A failed run must not fill the database disk: drop its partial files.
trap 'rm -rf -- "$stage"' ERR
# qdt_backup_blob holds the device backup contents (tens of GB, themselves
# backups): the server backup keeps the table definition and the backup
# catalogue but not the blob data, so a server restore has no device backup
# contents. No foreign key references the table.
for database in tacticalrmm meshcentral; do
  exclude=()
  [[ $database != tacticalrmm ]] || exclude=(--exclude-table-data=public.qdt_backup_blob)
  runuser -u postgres -- pg_dump --format=custom "${exclude[@]}" "$database" >"$stage/$database.dump"
  pg_restore --list "$stage/$database.dump" >/dev/null
done
runuser -u postgres -- pg_dumpall --roles-only >"$stage/roles.sql"
runuser -u postgres -- psql tacticalrmm -Atc 'SELECT (SELECT count(*) FROM agents_agent),(SELECT count(*) FROM accounts_user),(SELECT count(*) FROM authtoken_token)' >"$stage/counts.txt"
redis-cli --raw DUMP celery >"$stage/celery.redis-dump"
redis-cli --raw LRANGE celery 0 -1 | jq -s . >"$stage/celery.json"
jq -r '.[].headers.task' "$stage/celery.json" | sort | uniq -c >"$stage/celery-tasks.txt"
paths=(etc/nginx etc/caddy etc/systemd/system etc/qdt-rmm etc/letsencrypt etc/conf.d etc/ssl/tactical etc/nats etc/redis usr/local/bin/nats-api usr/local/bin/nats-server usr/local/sbin/qdt-rmm-server-backup usr/local/sbin/qdt-rmm-server-restore-check opt/rmm-go-trial opt/tactical root/rmm-go-trial-20260927/api.env var/www/rmm-custom rmm/api/tacticalrmm/tacticalrmm/private var/lib/qdt-rmm/service-desk)
while IFS= read -r path; do paths+=("${path#/}"); done < <(find /etc -maxdepth 1 -name '*rmm*.env' -type f)
while IFS= read -r path; do paths+=("${path#/}"); done < <(nginx -T 2>/dev/null | sed -n 's/^[[:space:]]*root[[:space:]]\([^;]*\);/\1/p' | sort -u)
existing=()
for path in "${paths[@]}"; do [[ ! -e /$path ]] || existing+=("$path"); done
tar --create --gzip --file="$stage/runtime.tar.gz" --directory=/ \
  --exclude='*/private/log' --exclude='*/rollback-*' --exclude='*/stage-*' \
  --exclude='*/rejected-artifacts' --exclude='*/python-retirement-*' "${existing[@]}"
tar -tzf "$stage/runtime.tar.gz" >/dev/null
crontab -u tactical -l >"$stage/tactical.crontab"
systemctl list-unit-files --no-pager >"$stage/unit-states.txt"
(cd "$stage" && sha256sum tacticalrmm.dump meshcentral.dump roles.sql counts.txt celery.redis-dump celery.json celery-tasks.txt runtime.tar.gz tactical.crontab unit-states.txt >SHA256SUMS)
destination="/rmmbackups/native/$(date -u +%Y%m%dT%H%M%SZ)"
[[ ! -e $destination ]]
mv -T "$stage" "$destination"
trap - ERR
printf 'Backup complete: %s\n' "$destination"
# Only after a verified new backup: remove the oldest beyond $keep.
find /rmmbackups/native -mindepth 1 -maxdepth 1 -type d -name '20*Z' | sort -r | tail -n +"$((keep + 1))" | while IFS= read -r old; do
  rm -rf -- "$old"
  printf 'Removed old backup: %s\n' "$old"
done
