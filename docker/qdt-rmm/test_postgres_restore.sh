#!/bin/sh
# Isolated native PostgreSQL restore drill; requires the disposable test container.
# This tests pg_dump/pg_restore, not the RMM transport or production storage.
set -eu
docker exec -i tacticalrmm-go-report-test sh -s <<'TEST'
set -eu
umask 077
work=$(mktemp -d /tmp/qdt-restore-test.XXXXXX)
suffix=${work##*.}
source_db=qdt_restore_source_$suffix
target_db=qdt_restore_target_$suffix
source_created=false
target_created=false
cleanup() {
    status=$?
    trap - EXIT
    if [ "$target_created" = true ]; then
        dropdb -U postgres "$target_db" || status=1
    fi
    if [ "$source_created" = true ]; then
        dropdb -U postgres "$source_db" || status=1
    fi
    rm -rf "$work"
    exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
createdb -U postgres -T template0 "$source_db"
source_created=true
createdb -U postgres -T template0 "$target_db"
target_created=true
psql -X -U postgres -v ON_ERROR_STOP=1 -d "$source_db" > /dev/null <<'SQL'
CREATE TABLE customers (id integer PRIMARY KEY, name text NOT NULL);
INSERT INTO customers VALUES (1, 'Kunde äöü ß 🚀');
CREATE TABLE proof (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    customer_id integer REFERENCES customers(id),
    label text NOT NULL UNIQUE,
    optional_value text,
    payload jsonb NOT NULL,
    binary_data bytea NOT NULL
);
INSERT INTO proof (customer_id, label, optional_value, payload, binary_data)
SELECT 1, 'Restore-Test äöü ' || n,
       CASE WHEN n % 2 = 0 THEN NULL ELSE E'Zeile\nTab\tEnde' END,
       jsonb_build_object('number', n, 'active', n % 2 = 0),
       decode(md5(n::text), 'hex')
FROM generate_series(1, 1000) n;
CREATE VIEW proof_summary AS SELECT customer_id, count(*) AS total FROM proof GROUP BY customer_id;
SQL
pg_dump -U postgres --no-password --format=custom --dbname="$source_db" > "$work/backup.dump"
pg_restore -U postgres --exit-on-error --single-transaction --dbname="$target_db" "$work/backup.dump"
for database in "$source_db" "$target_db"; do
    psql -X -U postgres -v ON_ERROR_STOP=1 -At -d "$database" > "$work/$database.data" <<'SQL'
SELECT row_to_json(c) FROM customers c ORDER BY id;
SELECT row_to_json(p) FROM proof p ORDER BY id;
SELECT row_to_json(s) FROM proof_summary s ORDER BY customer_id;
SELECT last_value, is_called FROM proof_id_seq;
SELECT conname, pg_get_constraintdef(oid) FROM pg_constraint
WHERE conrelid IN ('proof'::regclass, 'customers'::regclass) ORDER BY conname;
SQL
done
cmp "$work/$source_db.data" "$work/$target_db.data"
psql -X -U postgres -v ON_ERROR_STOP=1 -d "$target_db" > /dev/null <<'SQL'
DO $$
BEGIN
    IF (SELECT count(*) FROM proof) <> 1000 THEN RAISE EXCEPTION 'Row count differs'; END IF;
    IF nextval('proof_id_seq') <> 1001 THEN RAISE EXCEPTION 'Sequence differs'; END IF;
    BEGIN
        INSERT INTO proof (customer_id, label, payload, binary_data) VALUES (999, 'invalid', '{}', '\x00');
        RAISE EXCEPTION 'Foreign key missing';
    EXCEPTION WHEN foreign_key_violation THEN NULL;
    END;
END $$;
SQL
head -c 64 "$work/backup.dump" > "$work/truncated.dump"
if pg_restore --list "$work/truncated.dump" > /dev/null 2> "$work/truncated.stderr"; then
    echo 'FAIL: truncated archive was accepted' >&2
    exit 1
fi
pg_dump --version
printf 'PASS: 1000 rows, Unicode, NULL, JSON, binary data, view, constraints and sequence restored.\n'
printf 'PASS: truncated archive rejected.\n'
printf 'Restored data SHA-256: '
sha256sum "$work/$target_db.data" | cut -d ' ' -f 1
TEST
