# qdt-rmm

QDT RMM bundles the Go API and the current Vue frontend in an isolated Docker
Compose stack with PostgreSQL 18, Redis and NATS. No Python API or Django
fallback is started. The separate agent source is in `../rmmagent` and its
product/display name is **QDT RMM Agent**.

## Start locally

```sh
python3 docker/qdt-rmm/configure.py
docker compose pull db
docker compose up -d --build --wait
```

Open http://localhost:8088. User: `admin`. The generated password is the
`BOOTSTRAP_ADMIN_PASSWORD` value in the local, git-ignored `.env` (mode0600).
The setup command refuses to overwrite credentials. Bootstrap runs once and
never resets an existing password. At first login, configure two-factor auth.
Python is only used locally to generate configuration; the running API is Go.

Build agent downloads from the sibling `rmmagent` checkout with
`python3 docker/qdt-rmm/build_agents.py`. The frontend's Install Agent dialog can
then generate manual commands or PowerShell/Bash scripts. Downloads are served
under `/downloads/`. Windows amd64/386 and Linux/macOS amd64/arm64 are built;
wrapped EXE installers and other targets return an explicit unsupported response.

Windows builds can use your own PFX code-signing certificate. Configure the
certificate and password-file paths as described in [SIGNING.md](docker/qdt-rmm/SIGNING.md).
Signatures are verified before publication; failed signing preserves the previous
download. Current builds without certificate configuration are unsigned test builds.

Installer credentials expire after 1–24 hours and are scoped to the generating
user, site and monitoring type. Enrollment creates a separate agent identity.
NATS credentials are synchronized every two seconds and reloaded by the broker;
agents can publish/subscribe only to their own subject and publish RPC replies.
The API consumes heartbeat, hardware, disks, services, WMI and public-IP messages.
Software inventory and check-in configuration use authenticated agent HTTP routes.

Default installer URLs point to localhost:8088. To install on another machine,
configure `AGENT_API_URL`, `AGENT_ARTIFACT_BASE_URL`, `PUBLIC_ORIGINS` and the bind
address for that test environment, with HTTPS termination. Linux installation
requires systemd. The agent retains existing internal service/config paths for
compatibility. Generated installers use `-nomesh`; Mesh installation is separate.

## Services and data

- `web`: QDT-branded frontend and reverse proxy, port8088 on loopback.
- `api`: Go API, reachable by the browser under `/api/`, including WebSockets.
- `db`: latest `postgres:18-alpine` image, dedicated named volume.
- `redis`, `nats`: isolated internal services, no host ports.
- `bootstrap`: one-shot native Go initialization of a fresh SQL schema/account.
- `jobs`: optional one-shot Go jobs, available only through the `jobs` profile.

PostgreSQL18 mounts its persistent volume at `/var/lib/postgresql`, per the
[official image documentation](https://hub.docker.com/_/postgres).
The API uses a non-superuser database role. `.env` and Docker access are
administrative secrets; do not commit or distribute that file.

For a LAN hostname, change BIND_ADDRESS, HTTP_PORT and PUBLIC_ORIGINS together.
Put HTTPS termination in front for remote use. The frontend derives HTTP/HTTPS
and WebSocket URLs from its browser origin. API secrets never enter the JS bundle.
Stop with `docker compose down` (keeps data). Do not add `-v` unless deliberately
removing the entire test database. Existing PostgreSQL16/17 data directories
cannot be attached as PostgreSQL18 volumes; use a tested dump/restore migration.

This creates a fresh local environment. It does not replace the Proxmox test
instance or change production `rmm.q-dt.de`. MeshCentral and deployed agents
are not automatically imported or connected.

## Run native jobs locally

The API image also contains the native job command. On an initialized local stack:

```sh
docker compose --profile jobs build jobs
docker compose --profile jobs run --rm jobs
docker compose --profile jobs run --rm jobs --job send-due-reports --dry-run
docker compose --profile jobs run --rm jobs --job sync-windows-tasks --dry-run
```

The default command previews SNMP reading retention without deleting rows.
Keep `--dry-run` to preview other jobs; omitting it applies the selected job,
which can send reports or commands to agents. E-mail and Matrix worker flags
default to false; they do not disable explicit report or inventory digest jobs.
This service installs no recurring schedule. Retire the matching Python producer
before handing a job to an external scheduler; do not run both producers.

Fresh databases load all SQL files from `api/go/migrations` before granting the
application role access. Existing database volumes do not rerun init scripts:
for a local Compose database already initialized through migration 005, preview
and apply the extension upgrade with:

```sh
python3 docker/qdt-rmm/upgrade_database.py
python3 docker/qdt-rmm/upgrade_database.py --apply
```

The preview does not connect to Docker or the database. Apply runs migrations
006–011 and refreshes application-role grants in one PostgreSQL transaction.
A failed statement rolls the upgrade back; existing application rows remain in
place. Take a database backup before applying an upgrade. This command targets
only the Compose `db` service through a local Docker socket and does not restore
a missing baseline or upgrade an arbitrary Django schema. Existing column types
are checked; manually changed constraints, indexes and defaults require separate
review. Do not delete the volume to upgrade a database.
Run `python3 docker/qdt-rmm/test_compose_jobs.py` to check this Compose contract
using synthetic configuration, without starting services.
Upgrade tests run with `python3 docker/qdt-rmm/test_upgrade_database.py`;
setting `QDT_UPGRADE_TEST_CONTAINER` to a disposable PostgreSQL container also
checks rollback, repeat execution and grants in temporary databases.

## Current scope

Native Go check delivery and result evaluation cover disk, CPU, memory, services,
ping, scripts and event logs, including history and dashboard alert transitions.
Matrix notifications for check/task transitions have an opt-in native worker.
Other external notifications and remediation tasks remain unavailable and are
reported in the response and diagnostic log.

Native taskrunner callbacks and inventory asset writes are also available. SNMP
includes device discovery/scan, presets, history/counters, probe provisioning and
measurement ingestion with alarms. Remote polling rehearsal and production
scheduler handover remain open; task/report workstream limits are tracked below.
Encrypted document access
and report configuration writes/history reads are native. Documents require
the original Fernet key; Matrix delivery stays disabled by default. See
[configuration](docker/qdt-rmm/DOCUMENTS_AND_ALERTS.md) and
[migration workstreams](api/go/MIGRATION_WORKSTREAMS.md).
Unsupported operations must not be treated as functioning merely because a
list page opens. See `api/go/README.md` and staging notes for implementation detail.

Native agent enrollment and installer version checks are available at
`/api/v3/newagent/` and `/api/v3/installer/`, using an authenticated account with
installation permission and access to the target site. Mesh provisioning remains
separate. Agent `/api/v3/` and `/api/v4/` paths retain their
prefix at the proxy; frontend `/api/` paths still have it stripped.

The frontend is copied from the current source checkout, not the old deployed
bundle. See `frontend/README.md` for its source revision and existing test
mismatches. The public URL field names and database table names retain legacy
compatibility; they are not evidence of a Python runtime.

## Attribution

This project retains code and components originating from Tactical RMM.
Original licenses and notices remain in LICENSE.md, frontend/LICENSE.md and
README.upstream.md. Product branding does not remove those obligations.
