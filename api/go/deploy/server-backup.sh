#!/bin/bash
set -euo pipefail
umask 077
[[ $EUID == 0 ]] || { echo 'Run as root.' >&2; exit 1; }
[[ $# == 0 ]] || { echo 'Usage: server-backup.sh' >&2; exit 2; }
exec 9>/run/lock/qdt-rmm-server-backup.lock
flock -n 9 || { echo 'A server backup is already running.' >&2; exit 1; }
warn() {
  printf 'WARNING: %s\n' "$1" >&2
  logger -t qdt-rmm-server-backup -p user.warning -- "WARNING: $1" 2>/dev/null || true
}
# Optional root-owned settings (see SERVER_BACKUP.md): BACKUP_AGE_RECIPIENT,
# BACKUP_AGE_RECIPIENTS_FILE, BACKUP_GPG_RECIPIENT, BACKUP_OFFSITE_CMD.
# Read here, not only via systemd, because backup.sh starts this through sudo.
config=/etc/qdt-rmm/server-backup.env
if [[ -e $config || -L $config ]]; then
  [[ -f $config && ! -L $config && -O $config && -z $(find "$config" -maxdepth 0 \( -perm -0020 -o -perm -0002 \)) ]] ||
    { echo "$config must be a regular root-owned file without group/other write access." >&2; exit 2; }
  set -a
  # shellcheck source=/dev/null
  . "$config"
  set +a
fi
# Public-key encryption only: the private key stays offline, never on this server.
encrypt=() suffix=''
read -r -a age_recipients <<<"${BACKUP_AGE_RECIPIENT:-}"
read -r -a gpg_recipients <<<"${BACKUP_GPG_RECIPIENT:-}"
age_recipients_file=${BACKUP_AGE_RECIPIENTS_FILE:-}
if [[ ${#age_recipients[@]} -gt 0 || -n $age_recipients_file ]] && command -v age >/dev/null; then
  encrypt=(age) suffix=.tar.age
  for recipient in "${age_recipients[@]}"; do encrypt+=(-r "$recipient"); done
  if [[ -n $age_recipients_file ]]; then
    [[ -f $age_recipients_file && -r $age_recipients_file ]] || { echo 'BACKUP_AGE_RECIPIENTS_FILE is not a readable file.' >&2; exit 2; }
    encrypt+=(-R "$age_recipients_file")
  fi
elif [[ ${#gpg_recipients[@]} -gt 0 ]] && command -v gpg >/dev/null; then
  encrypt=(gpg --batch --no-tty --quiet --trust-model always --encrypt) suffix=.tar.gpg
  for recipient in "${gpg_recipients[@]}"; do
    # Full fingerprints only: a short ID or name could select an unintended key.
    [[ $recipient =~ ^[0-9A-Fa-f]{40}$ ]] || { echo 'BACKUP_GPG_RECIPIENT must list full 40-character key fingerprints.' >&2; exit 2; }
    encrypt+=(--recipient "$recipient")
  done
elif [[ ${#age_recipients[@]} -gt 0 || -n $age_recipients_file || ${#gpg_recipients[@]} -gt 0 ]]; then
  echo 'Backup encryption is configured, but neither age nor gpg is usable for it; refusing a plaintext backup.' >&2
  exit 1
else
  warn 'No BACKUP_AGE_RECIPIENT/BACKUP_GPG_RECIPIENT configured: the server backup, including database dumps, api.env and TLS keys, is stored UNENCRYPTED.'
fi
install -d -m 0700 /rmmbackups/native
backups() {
  find /rmmbackups/native -mindepth 1 -maxdepth 1 \( \( -type d -name '20*Z' \) -o \( -type f \( -name '20*Z.tar.age' -o -name '20*Z.tar.gpg' \) \) \) | sort
}
# Backups share the database disk: keep this many complete backups and
# require room for one more (size of the newest plus 10 GiB reserve).
# Encryption briefly needs the plaintext stage and the encrypted copy at once.
keep=${QDT_SERVER_BACKUP_KEEP:-2}
[[ $keep =~ ^[1-9][0-9]*$ ]] || { echo 'QDT_SERVER_BACKUP_KEEP must be a positive integer.' >&2; exit 2; }
latest=$(backups | tail -n 1)
needed_kb=10485760
if [[ -n $latest ]]; then
  latest_kb=$(du -sk "$latest" | cut -f1)
  needed_kb=$((needed_kb + latest_kb))
  [[ ${#encrypt[@]} == 0 ]] || needed_kb=$((needed_kb + latest_kb))
fi
available_kb=$(df -Pk /rmmbackups/native | awk 'NR == 2 {print $4}')
[[ $available_kb -ge $needed_kb ]] || { echo "Backup needs $((needed_kb / 1048576)) GiB free, $((available_kb / 1048576)) GiB available; keep database disk space reserved." >&2; exit 1; }
stage=$(mktemp -d /rmmbackups/native/.pending.XXXXXXXX)
partial=''
# A failed run must not fill the database disk, and no plaintext stage may
# outlive the run: drop partial and staged files on every exit.
# shellcheck disable=SC2329 # invoked by the EXIT trap
cleanup() {
  rm -rf -- "$stage"
  [[ -z $partial ]] || rm -f -- "$partial"
}
trap cleanup EXIT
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
[[ ! -e $destination && ! -e $destination$suffix ]]
if [[ ${#encrypt[@]} == 0 ]]; then
  mv -T "$stage" "$destination"
else
  # The verified stage becomes one encrypted archive; SHA256SUMS inside it
  # covers the decrypted files. Only the encrypted file is kept.
  partial="$destination$suffix.partial"
  tar --create --file=- --directory="$stage" . | "${encrypt[@]}" >"$partial"
  [[ -s $partial ]]
  mv -- "$partial" "$destination$suffix"
  partial=''
  rm -rf -- "$stage"
  destination+=$suffix
fi
printf 'Backup complete: %s\n' "$destination"
status=0
if [[ -n ${BACKUP_OFFSITE_CMD:-} ]]; then
  if [[ ${#encrypt[@]} == 0 ]]; then
    warn 'BACKUP_OFFSITE_CMD skipped: an unencrypted backup is never copied offsite.'
    status=1
  elif ! sh -c "$BACKUP_OFFSITE_CMD \"\$1\"" qdt-rmm-offsite "$destination"; then
    warn "Offsite copy failed; the local backup $destination is kept."
    status=1
  fi
fi
# Only after a verified new backup: remove the oldest beyond $keep.
backups | sort -r | tail -n +"$((keep + 1))" | while IFS= read -r old; do
  rm -rf -- "$old"
  printf 'Removed old backup: %s\n' "$old"
done
exit "$status"
