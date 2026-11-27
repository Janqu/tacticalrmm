#!/bin/bash
set -euo pipefail
umask 077
[[ $EUID == 0 && $# == 1 && -d $1 ]] || { echo 'Usage (root): server-restore-check.sh BACKUP_DIRECTORY' >&2; exit 2; }
backup=$(realpath -- "$1")
[[ $backup == /rmmbackups/native/* && -f $backup/SHA256SUMS ]]
(cd "$backup" && sha256sum --check SHA256SUMS)
database="qdt_restore_verify_$(date -u +%Y%m%d%H%M%S)_$$"
runuser -u postgres -- createdb --template=template0 "$database"
trap 'runuser -u postgres -- dropdb --if-exists "$database"' EXIT
runuser -u postgres -- pg_restore --exit-on-error --no-owner --no-privileges --dbname="$database" <"$backup/tacticalrmm.dump"
if [[ -f $backup/native-migrations.sql ]]; then
  runuser -u postgres -- psql "$database" -v ON_ERROR_STOP=1 --single-transaction <"$backup/native-migrations.sql"
fi
counts=$(runuser -u postgres -- psql "$database" -Atc 'SELECT (SELECT count(*) FROM agents_agent),(SELECT count(*) FROM accounts_user),(SELECT count(*) FROM authtoken_token)')
[[ $counts == "$(<"$backup/counts.txt")" ]] || { echo 'Restored row counts differ.' >&2; exit 1; }
tar -tzf "$backup/runtime.tar.gz" >/dev/null
if [[ -f $backup/native-cutover.tar.gz ]]; then
  tar -tzf "$backup/native-cutover.tar.gz" >/dev/null
fi
printf 'Isolated PostgreSQL restore verified: agents|users|tokens=%s\n' "$counts"
