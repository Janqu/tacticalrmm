#!/usr/bin/env python3
"""Explicit upgrade of the existing local Compose database, never a scheduler.

Preview is offline. --apply uses the Compose db container's local PostgreSQL
socket and POSTGRES_USER/POSTGRES_DB; no credentials or external DSN are read.
Existing columns are checked before CREATE IF NOT EXISTS. This is not a full
schema diff: manually altered constraints, indexes and defaults need review.
"""
import argparse
import os
from pathlib import Path
import subprocess

ROOT = Path(__file__).resolve().parents[2]
MIGRATIONS = (
    "006_email_delivery_queue.sql",
    "007_inventory_digest.sql",
    "008_push_delivery_queue.sql",
    "009_windows_task_sync_claim.sql",
    "010_scheduled_task_claim.sql",
    "011_snmp_alert_context.sql",
)
BASELINE_TABLES = (
    "accounts_user", "agents_agent", "agents_agenthistory", "agents_note",
    "agents_pushtoken", "alerts_alert", "alerts_matrixdelivery",
    "autotasks_automatedtask", "qdt_inventory_asset", "qdt_snmp_snmpdevice",
    "go_mesh_sync", "go_script_note_completion", "qdt_matrix_delivery_queue",
    "qdt_task_dispatch",
)
# Guard critical identity/state columns; authoritative DDL remains in migrations.
EXISTING_COLUMNS = {
    "qdt_email_delivery_queue": "alert_id:int4 recovery:bool state:text created_at:timestamptz expires_at:timestamptz attempted_at:timestamptz completed_at:timestamptz last_error:text",
    "qdt_inventory_digest_claim": "asset_id:int8 kind:text due_date:date batch_id:uuid state:text attempted_at:timestamptz completed_at:timestamptz",
    "qdt_push_delivery_queue": "id:int8 alert_id:int8 token_id:int8 user_id:int8 site_id:int8 state:text attempts:int4 created_at:timestamptz expires_at:timestamptz next_attempt_at:timestamptz attempted_at:timestamptz completed_at:timestamptz last_error:text",
    "qdt_windows_task_sync_claim": "agent_id:int4 task_id:int8 claimed_at:timestamptz",
    "qdt_scheduled_task_claim": "agent_id:int4 task_id:int8 occurrence:varchar claimed_at:timestamptz state:text finished_at:timestamptz",
    "qdt_snmp_alert_context": "alert_id:int4 device_id:int8 site_id:int8",
}


def build_upgrade_sql():
    """One psql transaction owns the advisory lock, guards, DDL and grants."""
    required = ", ".join("'" + name + "'" for name in BASELINE_TABLES)
    columns = []
    for table, specs in EXISTING_COLUMNS.items():
        for spec in specs.split():
            column, kind = spec.split(":")
            columns.append(f"('{table}', '{column}', '{kind}')")
    values = ",\n            ".join(columns)
    sql = f"""SET LOCAL search_path = public;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '2min';
SELECT pg_advisory_xact_lock(1363432533, 11);
DO $upgrade_guard$
DECLARE item text; expected record; target regclass;
BEGIN
    FOREACH item IN ARRAY ARRAY[{required}] LOOP
        target := to_regclass('public.' || item);
        IF target IS NULL OR NOT EXISTS (
            SELECT 1 FROM pg_class WHERE oid=target AND relkind='r'
        ) THEN
            RAISE EXCEPTION 'Missing local Compose baseline table: %', item;
        END IF;
    END LOOP;
    FOR expected IN SELECT * FROM (VALUES
            {values}
    ) AS columns(table_name, column_name, type_name) LOOP
        target := to_regclass('public.' || expected.table_name);
        IF target IS NOT NULL AND NOT EXISTS (
            SELECT 1 FROM pg_attribute a JOIN pg_type t ON t.oid=a.atttypid
            JOIN pg_class c ON c.oid=a.attrelid
            WHERE a.attrelid=target AND a.attname=expected.column_name
                AND NOT a.attisdropped AND c.relkind='r'
                AND t.typnamespace='pg_catalog'::regnamespace
                AND t.typname=expected.type_name
        ) THEN
            RAISE EXCEPTION 'Existing migration table has incompatible column: %.%',
                expected.table_name, expected.column_name;
        END IF;
    END LOOP;
END
$upgrade_guard$;
"""
    for name in MIGRATIONS:
        sql += "\n-- " + name + "\n" + (ROOT / "api/go/migrations" / name).read_text() + "\n"
    sql += "\n-- 999-grants.sql\n" + (ROOT / "docker/qdt-rmm/999-grants.sql").read_text() + "\n"
    return sql


def local_docker_host():
    """Resolve Docker's context/host precedence without contacting the daemon."""
    context = os.environ.get("DOCKER_CONTEXT", "").strip()
    host = os.environ.get("DOCKER_HOST", "").strip()
    if context or not host:
        command = ["docker", "context", "inspect"]
        if context:
            command.append(context)
        command += ["--format", "{{.Endpoints.docker.Host}}"]
        result = subprocess.run(command, text=True, capture_output=True, timeout=15, check=False)
        if result.returncode:
            raise ValueError("Cannot resolve local Docker endpoint")
        host = result.stdout.strip()
    if not host.startswith("unix:///") or any(character in host for character in ("\n", "\r", "\x00")):
        raise ValueError("Only a local Docker Unix socket is allowed")
    return host


def compose_command(host):
    # Fixed container/service and socket. POSTGRES_DB must match this stack;
    # neither a caller argument nor a libpq environment variable can redirect it.
    command = (
        'test "$POSTGRES_DB" = qdt_rmm || exit 64; '
        'exec psql -X --set ON_ERROR_STOP=1 --single-transaction '
        '--host=/var/run/postgresql --username="$POSTGRES_USER" '
        '--dbname="$POSTGRES_DB" --file=-'
    )
    return ["docker", "--host", host, "compose", "--project-name", "qdt-rmm", "-f", str(ROOT / "compose.yaml"), "exec", "-T", "db", "sh", "-c", command]


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--apply", action="store_true", help="apply the listed SQL atomically to the running local Compose database")
    args = parser.parse_args(argv)
    print("Local Compose upgrade candidates (existing tables are retained):")
    for name in MIGRATIONS:
        print("  " + name)
    print("  999-grants.sql")
    print("Target: Compose service db, local socket, database qdt_rmm.")
    print("Baseline 000/001/002/004/005 required; 000 is never replayed.")
    print("One transaction, advisory lock, 5-second lock timeout; no data backfill or job execution.")
    print("Existing column types are checked; altered constraints/indexes/defaults require separate review.")
    if not args.apply:
        print("Preview only: no database connection. Use --apply to execute.")
        return 0
    try:
        sql = build_upgrade_sql()
        host = local_docker_host()
        environment = dict(os.environ)
        environment.pop("DOCKER_CONTEXT", None)
        environment.pop("DOCKER_HOST", None)
        result = subprocess.run(compose_command(host), input=sql, text=True, capture_output=True, cwd=ROOT, env=environment, timeout=180, check=False)
    except ValueError:
        print("Upgrade refused: cannot confirm a local Docker Unix socket. Remote Docker endpoints are not allowed.")
        return 1
    except (OSError, subprocess.TimeoutExpired):
        print("Upgrade did not complete. Inspect the local container before retrying; no output containing credentials is displayed.")
        return 1
    if result.returncode:
        print("Upgrade failed or completion could not be confirmed. Changes are transactional; inspect the local database before retrying. Check baseline, schema drift, role and container availability.")
        return 1
    print("Local database upgrade committed. Existing data was retained; no jobs were started.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
