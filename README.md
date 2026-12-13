# qdt-rmm

QDT RMM bundles the Go API and the current Vue frontend in an isolated Docker
Compose stack with PostgreSQL 18, Redis and NATS. No Python API or Django
fallback is started. The separate agent source is in `../rmmagent` and its
product/display name is **QDT RMM Agent**.

## Start locally

```sh
go run ./api/go/cmd/configure/main.go
docker compose pull db
docker compose up -d --build --wait
```

Open http://localhost:8088. User: `admin`. The generated password is the
`BOOTSTRAP_ADMIN_PASSWORD` value in the local, git-ignored `.env` (mode0600).
The setup command refuses to overwrite credentials. Bootstrap runs once and
never resets an existing password. At first login, configure two-factor auth.
Run setup from the repository root with Go installed. Use `--output /path/to/.env`
to create configuration elsewhere. Setup, database upgrades, agent builds, CI,
release images and the running API use Go. Historical Django parity tools are
optional migration evidence and are not part of the build or release path.

Check the running local proxy with `go run ./api/go/cmd/check-routes/main.go`.
It checks six routes using unauthenticated GET requests, expects protected
endpoints to return 401 and rejects redirects. It performs no device operations.

Build agent downloads from the sibling `rmmagent` checkout with
`go run ./api/go/cmd/build-agents/main.go` from the repository root. Optional
`--source` and `--output` flags select the source checkout and artifact directory.
Add `--windows-ui` when building Windows artifacts that should show the native
Fyne token-entry installer window; this requires a CGO-capable Windows build
toolchain (`CC`, `x86_64-w64-mingw32-gcc` and `i686-w64-mingw32-gcc`). Without
that flag, `installui` falls back to the terminal prompt. Set the update public key
`QDT_AGENT_UPDATE_PUBKEYS` (see `api/go/deploy/AGENT_RELEASES.md`); without it the build
stops unless `QDT_AGENT_UPDATE_ALLOW_UNSIGNED=1` marks a local test build.

```sh
QDT_AGENT_UPDATE_PUBKEYS=<base64-public-key> go run ./api/go/cmd/build-agents/main.go
QDT_AGENT_UPDATE_ALLOW_UNSIGNED=1 go run ./api/go/cmd/build-agents/main.go --windows-ui
```

The frontend's Install Agent dialog can
then generate manual commands or PowerShell/Bash scripts. Downloads are served
under `/downloads/`. Windows amd64/386 and Linux/macOS amd64/arm64 are built.
Windows amd64 additionally supports Easy Setup: select a site, a device limit
and a validity of 1–24 hours, then download the personalized EXE and start it on
the target PCs with administrator approval. It requires a separately
signed bootstrap configured on the API; see the
[Easy Setup build and deployment instructions](api/go/deploy/EASY_SETUP.md).
Other targets return an explicit unsupported response.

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
compatibility. Generated installers use `-nomesh`; MeshCentral is retired (removed 2026-12-13).

## Services and data

- `web`: QDT-branded frontend and reverse proxy, port8088 on loopback.
- `api`: Go API, reachable by the browser under `/api/`, including WebSockets.
- `db`: latest `postgres:18-alpine` image, dedicated named volume.
- `redis`, `nats`: isolated internal services, no host ports. Redis requires
  `REDIS_PASSWORD` (`requirepass`); the API gets it inside `REDIS_URL` and
  `DJANGO_CACHE_REDIS_URL`.
- `bootstrap`: one-shot native Go initialization of a fresh SQL schema/account.
- `jobs`: optional one-shot Go jobs, available only through the `jobs` profile.

`db` and `redis` are attached only to the internal `backend` network. `api`,
`jobs` and `bootstrap` join it; `web` (nginx) and `nats` do not, so the
browser-facing proxy cannot reach PostgreSQL or Redis. The internal API URLs keep
`sslmode=disable` because this traffic never leaves the host-local Docker bridge.

Existing installations created before `REDIS_PASSWORD`: Compose refuses to start
until it is set (running containers are untouched). Add it once, then recreate:

```sh
printf 'REDIS_PASSWORD=%s\n' "$(openssl rand -hex 32)" >> .env
docker compose up -d --wait
```

Use hex (URL- and config-safe) values only. Redis data and the AOF volume are kept.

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
instance or change production `rmm.q-dt.de`. Deployed agents are not
automatically imported or connected.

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
go run ./api/go/cmd/upgrade-database/main.go
go run ./api/go/cmd/upgrade-database/main.go --apply
```

Run from the repository root (or pass `--root /path/to/checkout` to a built binary).
The preview does not read configuration or connect to Docker or the database.
Apply runs migrations 006–011, 023–025, 027 and 028 and refreshes application-role
grants in one PostgreSQL transaction. Backup migrations 012–022, 026 and 029 are
not included in this upgrade command.
A failed statement rolls the upgrade back; existing application rows remain in
place. Take a database backup before applying an upgrade. This command targets
only the Compose `db` service through a local Docker socket and does not restore
a missing baseline or upgrade an arbitrary Django schema. Existing column types
are checked; manually changed constraints, indexes and defaults require separate
review. Do not delete the volume to upgrade a database.
Run `go test ./api/go/deploy -run '^TestCompose'` to check this Compose contract
using synthetic configuration, without starting services.
Upgrade tests run from `api/go` with `go test -race ./cmd/upgrade-database`;
setting `QDT_UPGRADE_TEST_CONTAINER` to a disposable local PostgreSQL container
also checks rollback, repeat execution and grants in temporary databases.

## Current scope

The **Mobile Geräte** pilot provides site-scoped inventory for customer-owned
Android, iOS and iPadOS devices. Android additionally supports connecting an
existing customer enterprise/policy, single-use enrollment QR codes and manual
Google status sync and enrollment-code revocation. Apple enrollment and device commands are not implemented.
Apply migrations 023–025 before running the updated API. See
[MDM setup and remaining work](api/go/MDM.md).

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
installation permission and access to the target site. Agent `/api/v3/` and
`/api/v4/` paths retain their prefix at the proxy; frontend `/api/` paths still have it stripped.

The frontend is copied from the current source checkout, not the old deployed
bundle. See `frontend/README.md` for its source revision and existing test
mismatches. The public URL field names and database table names retain legacy
compatibility; they are not evidence of a Python runtime.

## Repository layout

This repository is the **QDT RMM backend**: Go API, MCP tooling, backup
workers, agent enrollment, and the Docker Compose
stack. The `frontend/` directory holds a copy of the Web build that the Go
proxy serves, not its source.

The **Vue source** lives in a sibling repository, `tacticalrmm-web`. The
frontend in this repo is built from that source and copied in. See
`frontend/README.md` for the source revision this checkout is pinned to,
and the sibling repo's history for changes.

## Attribution

This project retains code and components originating from Tactical RMM.
Original licenses and notices remain in LICENSE.md, frontend/LICENSE.md and
README.upstream.md. Product branding does not remove those obligations.
