# Go backend port

Work in progress: this module is **not yet a replacement for Django**.
The target is the complete backend, including HTTP, WebSockets, background jobs,
SSO, reporting, SNMP, inventory, Matrix, push notifications and MCP.

The implementation uses Fiber v3, GORM and PostgreSQL. Versions are pinned in
`go.mod` / `go.sum`. The existing NATS Go module remains separate.

## Implemented

Existing Knox tokens and `X-API-KEY` credentials, token expiration/renewal,
active-user checks, role permissions and these method/path combinations:

| Method | Path |
| --- | --- |
| GET | `/` |
| GET | `/core/version/` |
| GET, PUT | `/core/settings/` |
| GET, POST | `/core/urlaction/` |
| PUT, DELETE | `/core/urlaction/<int:pk>/` |
| GET, POST | `/core/keystore/` |
| PUT, DELETE | `/core/keystore/<int:pk>/` |
| GET, DELETE | `/core/codesign/` |
| GET, POST | `/clients/` |
| GET, PUT, DELETE | `/clients/<int:pk>/` |
| GET, POST | `/clients/sites/` |
| GET, PUT, DELETE | `/clients/sites/<int:pk>/` |
| GET, PATCH, POST | `/core/customfields/` |
| GET, PUT, DELETE | `/core/customfields/<int:pk>/` |
| POST | `/v2/checkcreds/` |
| POST | `/v2/login/` |
| POST | `/logout/` |
| POST | `/logoutall/` |
| GET, POST | `/accounts/users/` |
| GET, PUT, DELETE | `/accounts/<int:pk>/users/` |
| GET, DELETE | `/accounts/users/<int:pk>/sessions/` |
| DELETE | `/accounts/sessions/<str:pk>/` |
| GET, POST | `/accounts/roles/` |
| GET, PUT, DELETE | `/accounts/roles/<int:pk>/` |
| GET, POST | `/accounts/apikeys/` |
| PUT, DELETE | `/accounts/apikeys/<int:pk>/` |
| PATCH | `/accounts/users/ui/` |
| PUT | `/accounts/resetpw/` |
| PUT | `/accounts/reset2fa/` |
| POST | `/accounts/users/setup_totp/` |
| POST, PUT | `/accounts/users/reset/` |
| POST, PUT | `/accounts/users/reset_totp/` |
| GET, HEAD | `/agents/` |
| GET, HEAD | `/agents/history/`, `/agents/<agent_id>/history/` |
| GET, HEAD | `/agents/v2/history/`, `/agents/v2/<agent_id>/history/` |
| GET, HEAD | `/agents/notes/`, `/agents/notes/<int:pk>/`, `/agents/<agent_id>/notes/` |
| GET, HEAD, POST | `/scripts/` |
| GET, HEAD, PUT, DELETE | `/scripts/<int:pk>/` |
| GET, HEAD, POST | `/scripts/snippets/` |
| GET, HEAD, PUT, DELETE | `/scripts/snippets/<int:pk>/` |
| GET, HEAD | `/automation/policies/`, `/automation/policies/<int:pk>/` |
| GET, HEAD | `/automation/policies/overview/`, `/automation/policies/<int:pk>/related/` |
| GET, HEAD | `/alerts/templates/`, `/alerts/templates/<int:pk>/`, `/alerts/templates/<int:pk>/related/` |
| GET, HEAD, PUT, DELETE | `/alerts/<int:pk>/` |
| POST | `/alerts/bulk/` |
| POST, PATCH | `/alerts/` |
| GET, HEAD | `/checks/`, `/checks/<int:pk>/`, `/automation/policies/<int:policy>/checks/` |
| PATCH | `/checks/<int:pk>/history/` |
| GET, HEAD | `/automation/checks/<int:check>/status/` |
| GET, HEAD | `/tasks/`, `/tasks/<int:pk>/`, `/automation/policies/<int:policy>/tasks/` |
| GET, HEAD | `/automation/tasks/<int:task>/status/`, `/automation/tasks/<int:task>/run/` |
| GET, HEAD | `/agents/<agent_id>/checks/`, `/agents/<agent_id>/tasks/` |
| POST | `/automation/patchpolicy/`, `/automation/patchpolicy/reset/` |
| PUT, DELETE | `/automation/patchpolicy/<int:pk>/` |
| PATCH | `/logs/audit/`, `/logs/debug/` |
| GET, HEAD | `/software/`, `/software/<agent_id>/` |
| GET | `/software/chocos/` |
| GET, HEAD | `/winupdate/<agent_id>/` |
| PUT | `/winupdate/<int:pk>/`, `/winupdate/bulk/` |
| POST | `/winupdate/<agent_id>/scan/` |
| POST | `/winupdate/<agent_id>/install/` |
| POST (remote, `output="wait"`) | `/agents/<agent_id>/runscript/` |
| POST (agent token) | `/api/v3/winupdates/`, `/api/v3/superseded/` |
| GET, HEAD | `/logs/pendingactions/`, `/agents/<agent_id>/pendingactions/` |
| DELETE | `/logs/pendingactions/<int:pk>/` (scheduled reboots require NATS) |
| GET | `/agents/<agent_id>/ping/` (requires NATS) |
| POST | `/checks/<agent_id>/run/` (requires NATS) |
| POST | `/agents/<agent_id>/wmi/` (requires NATS) |
| GET, HEAD | `/agents/<agent_id>/processes/`, `/services/<agent_id>/`, `/services/<agent_id>/<svcname>/` (requires NATS) |
| DELETE | `/agents/<agent_id>/processes/<int:pid>/` (requires NATS) |
| POST, PUT | `/services/<agent_id>/<svcname>/` (requires NATS) |
| POST | `/agents/<agent_id>/reboot/`, `/agents/<agent_id>/shutdown/` (requires NATS) |
| PATCH | `/agents/<agent_id>/reboot/` (scheduled reboot, requires NATS) |
| POST, PUT | `/software/<agent_id>/` (Chocolatey install / inventory refresh; requires NATS) |
| GET | `/agents/<agent_id>/eventlog/<logtype>/<days>/`, `/agents/<agent_id>/registry/` (requires NATS) |
| POST | `/agents/<agent_id>/registry/create-key/`, `rename-key/`, `create-value/`, `rename-value/`, `modify-value/` (requires NATS) |
| DELETE | `/agents/<agent_id>/registry/delete-key/`, `delete-value/` (requires NATS) |
| GET | `/agents/versions/` |
| GET, HEAD | `/agents/<agent_id>/terminal-defaults/`, `/agents/scripthistory/` |
| PATCH | `/api/v4/<agentid>/<pk>/chocoresult/` (DRF agent token) |
| POST | `/agents/<agent_id>/cmd/` (requires NATS) |
| PATCH | `/api/v3/<pk>/<agentid>/histresult/` (plain command/script results; DRF agent token) |
| POST | `/agents/notes/` |
| PUT, DELETE | `/agents/notes/<int:pk>/` |
| POST, DELETE | `/agents/push-token/` |
| POST | `/core/emailtest/` |

The account and client/site GET routes also serve HEAD, with Django's existing permission behavior.
Unimplemented routes currently return 404. No Python proxy or placeholder
success responses are used. This table is historical: as of 2026-10-02 346 of 365
Django routes (with methods) are served natively, measured by
`tools/compare_route_coverage.py`; the remaining 19 are mostly artifacts (two-URL
views, allauth under `/_allauth/...`) plus `/api/schema/` and swagger-ui. SSO
providers/settings and the OIDC flow are native (`tools/compare_sso.py`); OPTIONS
metadata is still pending.
CommonMiddleware redirects, full response-header parity and deployment-specific
settings overrides also need to be ported before cutover.

API-key mutations include Django-compatible validation and secret-free audit
projections. Each mutation and its audit entry share a transaction. UI updates
use an explicit field allowlist. Password resets use Django 4.2's default
PBKDF2-SHA256 format with 600,000 iterations; Django verifies generated hashes
in the differential tests. Existing Knox tokens remain valid, as in Django.
TOTP provisioning matches PyOTP's URI format and serializes concurrent setup
requests so only one request creates a secret.

Both administrative reset aliases use POST for password resets and PUT for
TOTP resets, matching Django's shared `UserActions` view. Users may reset their
own credentials without account-management permission. Other targets require
`can_manage_accounts`; the global local-logon block denies both cases. Configure
`ROOT_USER` to match Django's setting: other administrators cannot reset that
account, while the root user may reset itself. These routes follow Django's
`LocalUserPerms`, including its distinct behavior for SSO targets. They preserve
existing Knox tokens and update the audit metadata without logging credentials.

Role creation validates all declared permission flags, unique names and existing
client/site IDs. The role, relationship rows and Django-compatible creation audit
commit together. Unknown/read-only input is ignored, duplicate IDs collapse, and
failed writes roll back. Role creation does not dispatch a MeshCentral task in
Django. Role updates/deletions now commit their database changes, audit entries
and a durable MeshCentral request together. Updates preserve omitted flags/scopes;
deletions clear affected users' role IDs without changing their audit timestamps.
As in Django, scope-only edits do not appear in the role audit because its save
hook runs before many-to-many updates. Go authorization reads roles directly;
shared Django permission-cache invalidation in mixed deployments is not ported.

User creation follows Django's distinct create-view behavior: NFKC username
normalization, lowercasing the email domain, secure password hashing and the
existing UI defaults. First/last names retain whitespace on creation; integer
role IDs are applied while string role IDs are ignored. Supplied superuser/staff,
installer and other undeclared flags cannot grant privileges. PUT user updates
are partial and use the serializer field allowlist, including nullable roles,
login timestamps and normalized IP addresses. They preserve existing passwords,
TOTP secrets and Knox tokens. Account-management permission is always required;
root protection allows self-editing, matching the regular Django configuration.
User data, the creation/modification audits and Mesh requests commit together.

User listing includes literal case-insensitive search and social-account display
metadata for database-configured OIDC applications. Settings-backed social apps
and sites-framework overrides remain pending. Deletion reproduces Django-owned
dependent-row cascades and nullable ownership links, retaining unrelated records
and database sessions. Deletion, its audit and Mesh request commit atomically.

Agent reads (`agents_reads.go`, `agents_wmi.go`,
`agents_cache.go`) reproduce `AgentPerms`/`AgentNotesPerms`/`AgentHistoryPerms`,
`_has_perm_on_agent` and `filter_by_role`, including Django's quirks: HEAD is
checked as an edit/management request (`HEAD /agents/` is 403 or, as in Django,
a 500 from a missing `agent_id` kwarg) and unknown agents are 404 for scoped
users. The table serializer's WMI-derived fields are ported from `Agent`
properties. `checks` comes from Django's Redis cache (pickled dict, decoded by a
strict allow-list reader); set `DJANGO_CACHE_REDIS_URL` to the cache database
(Django uses db 10), otherwise detailed `GET /agents/` fails with 500 instead
of returning wrong data. Cache misses return Django's zero summary. Django
leaves these querysets unordered; Go orders by id. `tools/compare_agents_reads.py`
is wired into `compare_django.py`.

Agent note writes preserve management permissions, agent scope, nullable/blank
notes, partial updates, writable agent/user relationships and read-only timestamps.
Creation uses the authenticated author; Django has no audit or task hooks for
notes. Updates/deletions lock the note until the transaction commits. Deliberate
safety differences: reassignment also requires access to the destination agent
(Django checks only the source), and missing/invalid creation agent IDs return
400 instead of an unhandled exception. The agent-specific notes alias remains
read-only in Go; Django's POST alias raises a handler argument error.
`tools/compare_agents_reads.py` compares write responses and stored note data,
including denied requests and preservation of unrelated audit/user records.

Client/site reads include role scoping, custom fields, nested sites and the
Django-specific agent counts and maintenance annotations. Detail authorization
and HEAD permissions preserve the existing differences between clients and sites.
Custom-field arrays use ID order; Django defines no ordering for these rows, so
the comparison checks their content independently of database query-plan order.

Client/site writes and custom-field CRUD run in one transaction with their audit
rows (Django dispatches no MeshCentral task for them). Permissions, DRF validation
messages, Django's exact response strings (including the literal `{client} was
updated`), role-scope auto-grant on creation, `?move_to_site` agent moves and the
model collector's cascades (custom values, deployments, SNMP devices, reports,
role/policy/alert-template scope rows, SET_NULL history/task links; PROTECT/RESTRICT
rows fail with 500) are compared against Django in `tools/compare_client_writes.py`.
Deliberate differences: multi-step failures (invalid initial site, invalid custom-field
entry) roll back everything instead of leaving Django's partial client/site or its
add+delete audit pair; missing `client`/`site` keys and non-numeric `move_to_site`
return 400/404 instead of Django's unhandled 500. Changing a client/site policy or alert template is now native (shared
`enqueuePolicySync` / `sync-policy-cache` plus Django cache purge; `--client-writes-only` 346);
the refresh runs about 10 queries per agent inside the request. Still refused with
501 (no writes): moving a site to another client and client creation with
`initialsetup` (CoreSettings.save side effects).

The standalone `cmd/mesh-sync` command now implements the MeshCentral permission
reconciliation: eligible users, superuser overrides, client/site scopes, account
creation/deletion, device rights and display names. It reads the existing Django
tables through GORM and authenticates using MeshCentral's AES-GCM token format.
The same command also runs as a worker for durable requests from user creation/
updates/deletions and role updates/deletions. Other synchronization triggers
remain pending.

Login primitives now verify Django's default PBKDF2-SHA256, PBKDF2-SHA1,
Argon2id/Argon2i (version 19), bcrypt-SHA256 and scrypt password encodings.
They report required password upgrades after successful verification, perform
dummy hashing for unknown/unusable passwords and pad failed legacy PBKDF2 checks.
TOTP verification matches PyOTP 2.9's normalization and the existing ±10-step
window. `/v2/checkcreds/` issues a three-minute Knox token when TOTP needs setup;
`/v2/login/` verifies TOTP and issues a five-hour token. Login respects inactive,
dashboard-blocked, SSO and locally blocked accounts, upgrades old password hashes,
records audit events and last-login data, and creates Django-readable database
sessions with CSRF cookies. Same-user sessions are retained; anonymous sessions
rotate and different-user/password sessions are flushed. Existing session expiry
values and browser-close sessions are preserved. Login writes are transactional:
failed auditing/session/token persistence does not leave a partial login.

Redis minute/day throttles default to 10/300 per IP for each route, with independent
scopes and DRF-style `429`/`Retry-After`. Authenticated Token/API-key requests bypass
anonymous throttling, matching Django. Atomic Redis updates prevent concurrent
requests from exceeding the limit. Cache failures reject anonymous logins with 503.
Go throttle keys use a separate namespace from Django's serialized cache; a mixed
Django/Go deployment therefore does **not** share a single login attempt budget.
Malformed hashes fail closed. Resource limits reject PBKDF2 above 10 million
iterations, bcrypt cost above 16, Argon2 above 256 MiB/10 passes/32 lanes and
scrypt above 256 MiB or its bounded work parameters. Custom hashes beyond these
limits and Argon2 version 16 require explicit compatibility work before cutover.
Empty TOTP secrets always fail rather than accepting an OTP derived from no key.

Write endpoints currently accept JSON. Other parsers and exact malformed-JSON
diagnostics are pending. Missing or non-string/non-null reset passwords return
400 instead of reproducing Django's unhandled exception. Failed mutations roll
back their audit entries; failed auditing rolls back the mutation. These error
and concurrency behaviors are deliberate safety improvements, not parity claims.
User creation similarly rejects missing fields, invalid input types, null names,
null characters and oversized fields with 400 rather than reproducing unhandled
exceptions. A missing role or duplicate username leaves no account or audit
behind. Unusual IDNA mapping differences between Python and Go and custom Django
username/email validators require further compatibility work before cutover.
Missing login usernames/TOTP fields also return 400 instead of Django's unhandled
key lookup errors; empty TOTP secrets cannot authenticate.
Reset actions similarly return structured 400 responses for missing or invalid
IDs/passwords rather than reproducing unhandled lookup/type errors.

Core settings, URL actions and the key store follow Django's permission classes
(HEAD needs the edit permission, as in DRF), partial-serializer validation
(including nested list-item errors), token masking and audit rules. Django audits
CoreSettings and key-store values with plaintext secrets; Go writes `"[redacted]"`
for tokens, SMTP/Twilio/Mesh secrets and key-store values (changes are still
detected on the real values). Settings PUT commits the update, audit and a Mesh
outbox request together. Enabling SSO checks the sponsorship token like
`token_is_valid` (invalid: 423, nothing saved; Django crashes with a 500).
Changing the default workstation/server policy or alert template — and the
same fields on clients/sites, or a site's client — re-materializes every agent's
alert template in the same transaction (`cache_agents_alert_template`) and purges
Django's `site_*`/`agent_*` policy cache keys (`internal/httpapi/policy_cache.go`;
skipped without `DJANGO_CACHE_REDIS_URL`); every PUT also purges `core_settings`.
Not yet handled: HOSTED/DEMO overrides,
a missing settings row (Go returns 404), 403/405 responses for unsupported
methods on these paths, and the `all_timezones` list, which is generated from the
development host's `zoneinfo` (`internal/httpapi/core_timezones.go`).
Compare with `tools/compare_core.py` (run from `compare_django.py`).

## Run

Use Go 1.25 or newer and a **development copy** of the existing Django database:

```sh
export DATABASE_URL='postgresql://user:password@localhost:5432/trmm_dev?sslmode=disable'
export CORS_ALLOWED_ORIGINS='https://rmm.example.com'
# To enable login, use the SAME signing secret and cookie domain as Django:
export DJANGO_SECRET_KEY='your-development-django-secret'
export SESSION_COOKIE_DOMAIN='example.com'
export ROOT_USER='your-existing-root-username'
export REDIS_URL='redis://127.0.0.1:6379/0'
# Apply the explicit Go-owned outbox migration before using user or role mutations:
psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -f migrations/001_mesh_sync.sql
# Required only before enabling the Go note_async mode:
psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -f migrations/002_script_note_completion.sql
go run ./cmd/api
```

The default address is `127.0.0.1:8080`; override it with `LISTEN_ADDR`.
Database and table names are mapped explicitly. Startup does not create or
change the schema. The migrations add Go-owned outbox and note-completion tables; they do not alter
Django columns. The completion table references existing histories and notes. Credentials, SQL parameters and request bodies are not logged.
The first `CORS_ALLOWED_ORIGINS` entry supplies the TOTP issuer hostname, matching
Django's first frontend origin. New TOTP setup requires that origin to be set.
Without both `DJANGO_SECRET_KEY` and `REDIS_URL`, login returns 503; configuring
only one fails startup. Session cookies are Secure/HttpOnly/SameSite=Lax, matching
the repository settings. HTTPS termination and an ingress that replaces untrusted
`X-Forwarded-For` headers are required. Login audit IPs currently cover the direct
peer and first forwarded address; other IpWare header precedence is pending.
`LOGIN_THROTTLE_PREFIX` defaults to `trmm:go:throttle:` and must match across Go
workers. The four Django `TRMM_{CHECK_CREDS,LOGIN}_{MIN,DAY}_THROTTLE` environment
variables accept positive counts up to 10,000. Custom Django cookie settings,
`SECRET_KEY_FALLBACKS`, authentication backends, and DEBUG/DEMO TOTP bypasses are
not implemented; verify deployment overrides before cutover.

### MeshCentral synchronization

```sh
# DATABASE_URL points at the existing development database.
export MESH_WS_URL='wss://mesh.example.com'
go run ./cmd/mesh-sync --dry-run
go run ./cmd/mesh-sync
# Run alongside the API to process requests automatically:
go run ./cmd/mesh-sync --worker
# Or process at most one ready generation, suitable for an external scheduler:
go run ./cmd/mesh-sync --worker --once
```

`MESH_WS_URL` is the base URL, without `/control.ashx` or an authentication query;
it defaults to `ws://127.0.0.1:4430`. External MeshCentral deployments and custom
ports must set it explicitly. Credentials and the company name come from
`core_coresettings`. `TRMM_DISABLE_MESH_SYNC_TASK=true` skips the command entirely
and leaves durable requests pending.
In contrast, the database setting `sync_mesh_with_trmm=false` removes all
TRMM-managed MeshCentral accounts, matching Django. Managed accounts use Django's
existing `___<digits>` recognition rule; other accounts are preserved.

Dry runs query MeshCentral and print a deterministic plan without passwords or
authentication tokens. A PostgreSQL advisory lock prevents simultaneous Go runs;
it does **not** coordinate with Django's Redis lock. Run only one implementation's
synchronizer against a deployment. The database snapshot transaction ends before
network mutations. Each WebSocket request has a 120-second deadline and
each reconciliation a two-hour deadline; cancellation closes active connections.

The worker checks for pending requests every five seconds, then processes further
pending changes immediately after a successful run. One persistent row coalesces
requests using increasing generation numbers. It acknowledges only the generation
read before the run, preserving changes committed during synchronization. Failures
retain the request and schedule a retry after 30 seconds; a new mutation makes it
ready immediately. Delivery is at least once, so a crash after remote writes can
repeat reconciliation. No database transaction remains open during remote writes.
There is no separate broker or generic job framework. Deployment supervision and
the remaining Celery tasks/schedules are still pending.

To inspect progress:

```sql
SELECT generation, completed_generation, attempts, requested_at, next_attempt_at
FROM go_mesh_sync;
```

Equal generation counters mean the latest request completed. The absence of a row
means no request has been queued. A stopped worker leaves API changes committed
and their requests pending. If enqueueing fails, the user/role mutation and its audit
roll back together.

Compared with Python's fire-and-forget writes, Go requires mutation acknowledgments
and returns a failing exit status on errors. The request/response handling follows
[MeshCentral's server implementation](https://github.com/Ylianst/MeshCentral/blob/master/meshuser.js),
including the users response without a response ID. Earlier successful remote
changes cannot be rolled back; another run reconciles the current state. Existing
unlinked accounts are reused instead of being created twice. Invalid/duplicate
agent node IDs, malformed inventories and paginated node responses abort before
any mutation. Paging support remains pending. The source's chunk thresholds and
seven-second pauses are retained, once per chunk of changed devices.

## Checks

```sh
go test -race ./...
go vet ./...
python3 -m unittest discover -s tools -p 'test_*.py'
python3 tools/inventory.py --check
```

`internal/accounts/testdata/auth_vectors.json` contains 46 deterministic password
and TOTP cases generated by Django 4.2.30 and PyOTP 2.9.0. Go tests consume these
frozen reference results directly. The Python generator was retired after the
Go verification path became authoritative; changing the fixture requires an
explicit compatibility review against Django 4.2.30 and PyOTP 2.9.0.

`contracts/inventory.json` records Python source hashes, route declarations and
settings gates, handlers, model classes, tasks, schedules and MCP tools.
It includes local QDT extensions. It is a **static declaration inventory**, not
a resolved API schema or a claim that any listed feature is implemented.
Refresh it after reviewing Python changes with `python3 tools/inventory.py`.

The differential test builds tables from the actual Django models in a unique
PostgreSQL schema, seeds identical data for both implementations, then compares
status codes, JSON bodies, authentication challenges, token/API-key/user changes
and audit records. It verifies password hashes and provisioning URIs with Django
and PyOTP, and exercises transaction rollback and concurrent key/TOTP creation.
Login comparisons also verify issued token digests/lifetimes, cookie attributes,
session signatures in both directions, session rotation, password upgrades,
audits, per-minute/day throttles, cache failures and concurrent login limits.
Account-action cases cover self/administrator permissions, root protection and
local-logon blocking. Role cases compare every permission flag, scoped
relationships, duplicate names and the complete audit projection against Django.
It removes its schema afterward. It accepts only an explicitly supplied loopback
database whose name ends in `_test`.

```sh
docker run --detach --rm --name tacticalrmm-go-test \
  --publish 127.0.0.1:55439:5432 \
  --env POSTGRES_PASSWORD=trmm-test-only --env POSTGRES_DB=trmm_go_test postgres:16-alpine
docker run --detach --rm --name tacticalrmm-go-redis-test \
  --publish 127.0.0.1:56379:6379 redis:7-alpine
go build -o /tmp/tacticalrmm-go-api ./cmd/api
go build -o /tmp/tacticalrmm-go-mesh-sync ./cmd/mesh-sync
../tacticalrmm/.venv/bin/python tools/compare_django.py \
  --dsn postgresql://postgres:trmm-test-only@127.0.0.1:55439/trmm_go_test \
  --go-binary /tmp/tacticalrmm-go-api \
  --mesh-binary /tmp/tacticalrmm-go-mesh-sync
docker stop tacticalrmm-go-test
docker stop tacticalrmm-go-redis-test
```

This requires the existing Django requirements and their native libraries. On
Apple Silicon macOS with Homebrew, set `DYLD_FALLBACK_LIBRARY_PATH=/opt/homebrew/lib`
when running the reference test so WeasyPrint finds Pango/GObject.

With `--mesh-binary`, the same isolated Django schema also feeds a simulated
MeshCentral WebSocket server. The comparison executes the real Python task and
compares its mutations and resulting state with the Go command, including dry
runs and repeat execution. Python independently decrypts Go authentication tokens.
Failure checks cover invalid node IDs, rejected mutations and concurrent-run locks.
Go tests additionally cover missing/paginated inventories and cancellation.
Worker checks exercise API-to-Mesh dispatch, persisted retry delays, process
crash recovery, request coalescing, changes during synchronization, continuous
polling and graceful shutdown. User creation, renaming, deactivation and deletion are
verified through the API, outbox and simulated MeshCentral server. Account tests
also check Unicode normalization, email/IP validation, privilege-field rejection,
root protection, transaction rollback and concurrent username uniqueness.
Listing cases cover search escaping, social metadata and read permissions.
Deletion cases compare dependent records and injected rollback failures.
Client/site cases compare scoped responses, custom fields, counts and HEAD rules.
Role comparisons cover the complete mutation/audit
state and whether Django dispatches a task; injected outbox failures must roll
back the role, scope, user and audit changes.
These checks do not replace validation against a deployed MeshCentral version.

## Manager read migration

Script-library reads include hidden/community filters, separate list/detail fields
and nullable arrays. Automation Manager reads include policy definitions,
inheritance-based agent counts, patch settings and scoped assignments/overview.
Alerts Manager reads include template settings, relations and alert details.
All use the caller's existing authentication and Django's GET/HEAD permission
rules. Their differential tests run from `tools/compare_django.py` in CI. For
a focused local iteration, pass `--manager-reads-only` to the same harness; it
retains the isolated-schema and read-side-effect checks. The added coverage
contains 124 script, 112 automation and 340 alert comparisons. Lists for models
without Django ordering are compared as sets of records; ordered client/site
relations and array contents retain their exact ordering checks.

This stage did not migrate policy/check/task mutations, scheduled execution,
alert delivery or the MCP transport; policy/check/task writes are native since
2026-10-02 (`--checks-tasks-writes-only` 199, `--policy-alert-writes-only` 140). Production remains on Django until the
remaining side effects and cutover checks have passed.

## Script and alert writes

Script-library creation, editing and deletion preserve serializer validation,
community-script protections, audit projections and dependent-row cleanup.
Policy-linked edits invalidate the existing Redis cache namespace. Database
changes and audits are atomic; cache failure rolls back the edit. Audit values
use Django's default 512 KiB limit; custom AUDIT_MAX_VALUE_BYTES overrides remain
pending. Snippets support listing, detail, creation, editing and deletion, with
separate read and management permissions and no audit hooks (matching Django).

Existing alerts support editing, deletion and bulk resolve/snooze actions.
Matrix delivery rows and nullable SNMP links are handled transactionally.
These operations do not create alerts or send notifications. Deliberate safety
differences: reassignment also checks destination-agent permissions; malformed
bulk/snooze requests return 400 and missing deletes return 404 instead of Django's
unhandled 500. Late database failures roll back all dependent changes.

Run `tools/compare_django.py --write-flows-only` with the same local test database
arguments for the focused write checks: 82 script, 99 snippet and 93 alert
comparisons, including deliberate safety differences and rollback checks. The
default suite includes these checks.

## Monitoring reads

Check list/detail and policy-check lists include descriptions, assigned tasks,
direct alert-template settings and Django's empty result placeholders. Check
history uses PATCH with a CheckResult ID, matching Django; its descending time
order is preserved. Task list/detail and policy-task lists include schedule
descriptions, check names and direct alert-template settings. Automation check
and task status endpoints return stored result rows and hostnames. The task
`/run/` GET/HEAD alias reads status only; execution via POST remains unimplemented.

PATCH `/alerts/` supplies dashboard counts/top alerts and client, severity,
time, resolved and snoozed filters. Detail and query responses share one alert
serializer. Invalid or overflowing query inputs return explicit 400 responses
where Django may raise an unhandled exception.

Permissions follow Django, including management permissions for HEAD. Policy
status endpoints retain Django's automation-permission check without additional
client/site filtering; ordinary check/task lists and alert queries are scoped.
Agent-specific aliases also resolve inherited policies, as described below.

Run `tools/compare_django.py --monitoring-reads-only` with the local test database
arguments for 196 check, 280 task and 357 alert-query comparisons; the default
regression suite includes them. Unordered model lists are compared by content;
dashboard alert ordering and descending history ordering remain exact checks.

## Agent monitoring inheritance

Agent check/task reads combine direct entries with active agent, site, client
and default policies. They honor inheritance blocks, agent/site/client exclusions,
platform support and duplicate policy assignments. Enforced checks take priority;
inherited checks retain Django's type-group order. Results belong only to the
requested agent. Existing serializers are shared with the global/detail views.

Go deliberately recomputes from the database instead of loading Django's cached
Python model objects. Policy edits are therefore visible immediately; Python cache
entries remain untouched. Direct check override flags are reset/recomputed and
serialized in one transaction, with a lock on the agent and rollback on failure.
Unlike Django's first cold-cache response, the returned flags reflect that same
recomputation. Both GET and HEAD enforce agent scope; Django omits the HEAD check.

Use `tools/compare_django.py --agent-monitoring-only` for 73 inheritance,
result isolation, permission, freshness and rollback comparisons. This suite is
also part of the default regression run. These reads do not execute checks/tasks
or dispatch background jobs.

## Patch policy administration and logs

Automation patch policies support creation, partial editing and deletion, with
the existing Django defaults, validation and audit projections. Mutations and
audits commit together. Source and destination agents are both checked against
the caller's scope. Missing creation policy IDs and ownerless updates return 400
instead of Django's unhandled exceptions.

Bulk reset uses the existing client/site precedence and role scope. Only the eight
inheritance fields are reset; other patch settings and audit timestamps remain
unchanged. A missing/ambiguous agent policy or late database error rolls back the
whole reset, including audits. Malformed client/site selectors return 400.

Audit and debug log queries include scoped filters, nested site data, JSON values
and UTC timestamps. Audit paging preserves Django's page clamping and uses an
explicit sort-field allowlist. Debug queries retain the 1000-row limit. Audit
scope preserves Django's client-over-site precedence when both are restricted;
debug scope combines them. Invalid query inputs return 400. Configured timezone
validity is checked, although Django's ReadOnlyField timestamps do not use it.

`tools/compare_django.py --patch-logs-only` runs 47 CRUD/rollback, 112 bulk-reset
and 461 log-query checks. The default suite includes these checks. The shared
signed-integer validator also accepts negative numeric strings and integral
decimals; `--core-only` runs the existing core regression checks independently.
These operations do not install updates, execute agents or send notifications.

## Software, updates and pending actions

Software reads expose the stored global/per-agent inventory and latest Chocolatey
catalog. Missing or duplicate per-agent inventory rows retain Django's empty-list
response. Catalog access requires authentication and does not use software role
permissions; HEAD returns 405. Global inventory HEAD safely returns a scoped
response where Django's permission code raises a missing-argument exception.

Windows update reads format installation dates in the configured default timezone.
Single edits use the serializer field allowlist and check both current and new
agent ownership. Bulk approvals affect only accessible updates. These database
changes do not trigger update scans or installations and create no audit rows,
matching the plain Django model.

Pending-action reads include computed descriptions, due dates and expiry of
scheduled reboots in the agent/default timezone, including DST transitions.
Expiry and serialization are transactional; invalid records roll back the whole
request. Agent scope is also enforced for HEAD. Non-scheduled cancellations are
atomic and do not dispatch jobs. Scheduled reboot cancellation requires configured
NATS; without it, it returns 501 before any expiry or deletion.
Denied cancellation requests likewise cannot alter an expired reboot's status.

`tools/compare_django.py --endpoint-management-only` runs 142 software, 85 update
and 168 pending-action checks. The default suite includes these checks.

## Agent commands

Set `NATS_URL` to an explicit `nats://host:4222` or `tls://host:4222` endpoint.
Credentials belong in `NATS_USER` (default `tacticalrmm`) and `NATS_PASSWORD`
(defaults to `DJANGO_SECRET_KEY`), not in the URL. TLS certificate verification
remains enabled. Without configuration, command endpoints return 501.

Ping sends up to three requests. Single-agent check execution and scheduled reboot
cancellation send exactly one request, with no automatic retry after an ambiguous
timeout. Authorization and agent scope are checked before publication. Cancellation
deletes the locked pending row only after an `ok` acknowledgment. A subsequent DB
failure preserves the row but cannot undo the remote cancellation.

Transport uses the existing MessagePack protocol, bounded connection/request
deadlines and decoded reply sizes. The 1 MiB reply check happens after NATS receives
the message; configure the broker's `max_payload` to bound transport allocations.
Non-finite numbers, invalid UTF-8 and MessagePack extensions are rejected before
JSON serialization. No responder is treated as a timeout; invalid cancellation
replies return 502 without deleting the row. Invalid ping replies report offline.
`--agent-commands-only --nats-url nats://127.0.0.1:54222` runs isolated broker-backed
contracts with simulated agents. The test harness rejects non-loopback brokers and
does not inherit NATS configuration from the shell. CI runs this suite separately
from contracts that verify the unconfigured transport.

Process listing and termination enforce process-management permissions and agent
scope. PIDs must fit a nonnegative MessagePack uint64; oversized values return 400
before publication. Process lists must contain objects; malformed replies return
502. Termination is never retried. WMI refresh requires agent-edit permission and
accepts only `ok`; it triggers the agent's existing `sysinfo` flow.

Service list reads cache the reply in `agents_agent.services`; detail reads do not
change it. GET and HEAD preserve Django's command dispatch and cache behavior.
Names are URL-decoded before publication. For compatibility, service detail reads
still return the string `natsdown` with status 200, whereas list reads return 400.
Service actions support `start`, `stop` and `restart`; startup changes support
`auto`, `autodelay`, `manual` and `disabled`. Invalid inputs are rejected before
publication. Restart sends start only after a successful stop acknowledgment;
neither step is retried. A failed start cannot undo a successful stop. These
operations do not update the cached service list; refresh it to observe the result.
POSIX agents reject service actions, matching Django.

Service POST requests have a 75-second context deadline for both 32-second NATS
requests and connection setup. Other endpoints retain their 30-second context
deadline except the reads described below; the HTTP write ceiling is 200 seconds. Deployment proxies must permit
these longer requests. A proxy/client timeout cannot undo an issued agent command.

Power commands require reboot permission and agent scope. Immediate reboot and
shutdown each send one request and accept only `ok`. Scheduled reboots validate
the local date in the agent's timezone (core timezone when unset), including
Python-compatible DST fold/gap behavior. The scheduler expiration is five minutes
after the requested local wall time. Linux/macOS scheduling remains unsupported,
matching Django. Invalid dates and year overflow are rejected before publication.

Only an acknowledged schedule creates a pending action. A DB insert failure after
acknowledgment cannot undo the remote task; no automatic retry or compensation is
attempted. Power commands are tested only against simulated agents on a local broker.

The isolated broker suite covers 1,828 command/process/service/power/software/diagnostic
and raw-command/history-callback contracts. The
endpoint-management suite adds twenty-seven checks that all command routes fail with 501
without changing agent rows when NATS is not configured.

Software refresh retrieves the agent inventory and atomically updates its first
stored inventory row, or creates one if absent. Existing duplicate rows are kept
for Django compatibility. The short post-reply transaction serializes Go refreshes;
legacy Django callbacks can still create duplicates during a mixed deployment.

Chocolatey installation commits its pending action before dispatch so immediate
agent callbacks can find it. A positive acknowledgment retains it. Unlike Django,
ambiguous transport failures and malformed replies retain the pending action;
an explicit negative acknowledgment removes it only while still pending. A completed
callback is never discarded by this cleanup. Commands are never retried. No audit
or command-history rows are added, matching the source. Linux/macOS are rejected.
Software removal remains unported; installation completion uses the callback below.
Use `--software-writes-only --nats-url nats://127.0.0.1:54222` for the 108 focused
software contracts, including committed-row visibility before acknowledgment and
completed-callback preservation during failed dispatch.

Event-log reads preserve the log name and day count sent to the agent. `Security`
uses a 180-second agent timeout and 182-second NATS timeout; other logs use 30/32
seconds. HTTP context budgets are 195 and 40 seconds respectively. The existing
1 MiB decoded reply limit still applies, so large logs need a smaller day range.

Registry browsing requires agent version 2.10.0 or newer using PEP 440 comparison
against that boundary, with no platform restriction added beyond the source.
Path normalization, paging defaults and response fields match Django. It uses a
30-second NATS timeout within a 40-second HTTP context. Invalid versions return
400, unavailable transport returns 400, and malformed/structured-error replies
return 502 instead of Django's unhandled errors. HEAD returns 405 after permission
checks on both read endpoints.
Use `--diagnostic-reads-only --nats-url nats://127.0.0.1:54222` for the 74 event-log
and 106 registry-browse comparisons.

Registry writes use the same version, permission and agent-scope checks. Key and
value creation, deletion and renaming, plus value modification, preserve the
source payload and response fields. Paths are trimmed, type names uppercased,
and value names preserved. Invalid field types return 400 before dispatch.
Key renaming uses a 60-second NATS timeout and 70-second HTTP budget; other writes
use 30/40 seconds. Unknown or malformed replies cannot produce a success response.
No command is retried and no local database rows are changed. A lost response
cannot establish whether the remote registry change was applied.
Use `--registry-writes-only --nats-url nats://127.0.0.1:54222` for the 425 registry
write contracts. Read and write fixtures use separate agent subjects so they can
run concurrently against the isolated broker.

Agent version metadata returns the configured `LATEST_AGENT_VER` (default `2.11.0`,
matching Django settings) and role-scoped hostnames. Set the environment value to
match any Django local-settings override; this endpoint does not check for releases.
Terminal defaults resolve agent overrides against global shell settings, validate
custom executable paths and report support for the new terminal from version 2.11.0.
Go reads current global settings instead of reproducing Django's 600-second shell cache.

Script history filters script name and paired date ranges, optionally limiting the
newest rows. Unlike the unscoped Django source, Go applies customer/site scope before
the limit. Invalid limits and dates return 400 rather than an unhandled server error.
No remote commands run and no database rows change through these metadata endpoints.
Use `--agent-metadata-only` for 31 version, 138 terminal-default and 50 script-history
contracts. The default CI comparison includes these three flows.

The Chocolatey result callback authenticates against `authtoken_token`, separate
from dashboard Knox tokens and API keys. The token's active user must be linked to
the URL agent, and the pending action must belong to that agent and be a Chocolatey
installation. Mismatches and ID zero return 404. Results update only `output`,
`installed` and completion status under a row lock, preserving other details.
The source's output-text success heuristic is retained; invalid results/details
are rejected without changing the row. This is the first ported agent callback,
not the full v3/v4 API.
`--agent-callbacks-only` runs 57 authentication, ownership, result and rollback
contracts; the default CI suite includes them.

See [MIGRATION_NEXT.md](MIGRATION_NEXT.md) for the dependency-ordered execution,
publish, update and scheduler plan; [MIGRATION_WORKSTREAMS.md](MIGRATION_WORKSTREAMS.md)
tracks implemented slices and remaining work.

Single-agent raw commands support a validated 1–180 second execution timeout,
with a 190-second HTTP budget. Their history row commits before the NATS request
so early callbacks can update it. Delivery is never retried; history remains on
timeout or other ambiguous failures. Successful replies create the source-compatible
command audit with a JSON string value and the existing audit-size limit.

The v3 history callback supports plain `cmd_run` histories (`results`) and plain
`script_run` histories (`results` and `script_results`), including deleted script
relations. It binds the URL and history row to the agent token, locks the row,
and rejects attempted reassignment. Task, combined collector/note and legacy note histories
are now completed natively (migration 027; legacy note adoption); `output=email`
scripts queue SMTP when `QDT_EMAIL_DELIVERIES_ENABLED` is set.
Script collectors use the stored history field association and require a string
`script_results.stdout`. Field value and history are committed atomically;
failed validation or either database write rolls back both. Repeated callbacks
reapply the value without adding another value row, matching Django. A replay
can therefore overwrite a later manual field edit; this is not a no-op guarantee. JSON result shapes and large integers are preserved.
The API's 4 MiB request limit returns 413 without mutation; Django's larger-body
truncation behavior is not enabled. All 54 script-callback comparisons passed.
`--collector-callbacks-only` adds 156 contracts covering all field targets/types,
replay, concurrent callbacks and rollback of both history and field writes.

`--raw-commands-only --nats-url nats://127.0.0.1:54222` runs 82 locally verified
contracts, including a real callback from the simulated NATS agent before its
command acknowledgment. The shared audit change also passed all 158 core
contracts, `go test -race ./...` and `go vet ./...`. No production execution or
deployment was performed.

`--agent-writes-only --nats-url ...` runs 65 contracts for agent edit (PUT
/agents/<id>/, incl. alert-template re-evaluation with Django's two audit
entries, patch policy and custom fields), uninstall (DELETE, Django's full
collector cascade), the agent-scoped note/MeshCentral aliases and CodeSign
PATCH/POST against a local token-service stub. Deliberate differences: the edit
validates everything before one atomic commit (Django commits the agent before
a later policy/custom-field error) and also requires the destination site and
reassigned patch-policy agent to be in the caller's scope; uninstall checks
foreign keys (SNMP probe PROTECT, backup replicas) before publishing the
uninstall exactly once, then commits, then calls MeshCentral `removedevices`
once; NATS/Mesh failures are recorded in the debug log, never retried. With
`NATS_AUTH_CONFIG`, the committed delete (and user edit/delete) regenerates the
NATS authorization include immediately (Python `reload_nats`) on the
provisioner's goroutine; a failure is debug-logged and the two-second
synchronization retries. A valid CodeSign POST answers
501: Django would force upstream code-signed builds onto QDT agents.

### Publish transport and the first scheduled job

Pure script snippet, argument and environment transformations are implemented
with injected resolvers, preserving tested Python quoting and replacement
behavior. `python tools/compare_script_expansion.py` runs 394 comparisons against
the actual Python source functions plus 17 explicit unsupported-case checks.
Python-only regex constructs, ambiguous unordered objects and unsupported value
types are rejected. A read-only database resolver now supports explicitly listed
Agent/Site/Client scalar fields, their supported relations, all six custom-field
types/defaults, and exact global-key lookups. Its 181 isolated DB cases check
values and unchanged database state. It requires an already authorized root;
arbitrary properties, methods, model objects and unsupported fields are rejected.
Missing or duplicate global keys return typed errors without DebugLog writes.
Full property lookup remains pending. The synchronous execution route uses this
explicitly supported resolver subset and rejects unsupported forms before dispatch.

`agentbus.Client.Publish` sends once and waits for the broker's flush response.
Its timeout covers connection, send and flush. `PublishError.Ambiguous` marks
failures after sending may have begun; callers must retain execution state and
must not automatically resend. A successful flush does not establish agent
execution, including when there is no subscriber. Fake-peer failure tests and
an opt-in local-broker test cover this behavior; existing Request tests remain
enabled.

`cmd/scheduled-jobs` provides bounded one-shot jobs:

```sh
go build -o /tmp/tacticalrmm-go-jobs ./cmd/scheduled-jobs
# DATABASE_URL and LATEST_AGENT_VER must be explicitly configured.
/tmp/tacticalrmm-go-jobs --job resolve-pending-actions --dry-run
# Optional NATS_URL/NATS_USER/NATS_PASSWORD for scan publication:
/tmp/tacticalrmm-go-jobs --job auto-approve-win-updates --dry-run
```

The Docker image includes the same program at `/app/qdt-rmm-jobs`. From the
repository root, `docker compose --profile jobs run --rm jobs` previews SNMP
retention; append `--job <name> --dry-run` to select another preview. This opt-in
service installs no recurring scheduler. See the root README for fresh-database
initialization and existing-volume migration requirements.

Without `--dry-run`, `resolve-pending-actions` completes pending `agentupdate`
rows only when the agent's normalized PEP 440 version equals the configured
latest version and its source-compatible status is online. It reports selected,
eligible and updated counts. The transaction locks the relevant actions and
agents, aborts atomically on invalid versions or database errors, and prevents
concurrent Go job runs with an advisory lock. `--now` supplies a fixed RFC3339
clock for reproducible checks. No remote commands, notifications or other
pending-action types are processed.

The pending-actions CLI has a 35-second overall budget and the job a 30-second
budget; lock waits are limited to five seconds. All 22 isolated Django
comparisons passed.

`auto-approve-win-updates` mirrors the Celery auto-approve task: it prunes and
approves each agent under separate commits (approval failures skipped), then
publishes `getwinupdates` to online agents at version >= 1.3.0 in chunks of 40.
`TRMM_DISABLE_APPROVE_UPDATES_TASK` disables the job. `--scan-pause` and
`TRMM_WINUPDATE_APPROVE_SCAN_PAUSE_MS` control the inter-chunk delay. An invalid
version on an online agent aborts the scan phase after approvals have committed.
All 12 focused comparisons passed via
`--winupdate-auto-approve-only --jobs-binary ... --nats-url ...`.

No timer is installed for either job: disable and drain only Django's
corresponding producer before scheduling Go, and stop Go before restoring
Django on rollback. Other Celery jobs remain unchanged. Scheduled Windows
update installation is available as the one-shot `install-scheduled-win-updates`
job (also `agent-auto-update`, `resolve-alerts`, `cache-db-fields`, `core-maintenance`;
`--scheduled-maintenance-only` 35). No timers are installed; Celery still owns the
schedules. Handover needs `DJANGO_CACHE_REDIS_URL`, `AGENT_ARTIFACT_BASE_URL` and
`LATEST_AGENT_VER`.

### Windows update scan, install and result ingestion

The scan route requires Windows-update permission and agent scope. It commits
superseded-update cleanup before publishing `getwinupdates`, allowing an
immediate authenticated callback. Cleanup and scan ingestion share an agent
lock, but Django writers do not participate in that lock. A known pre-send
failure returns 503; an ambiguous publication returns 502 without a retry.
Broker acceptance is not scan completion. With NATS disabled, the route returns
501 before cleanup.

POST `/winupdate/<agent_id>/install/` reuses the same permission, scope and
publish budget. It commits superseded cleanup, effective-policy auto-approval
and approved GUID selection before publishing `installwinupdates`. Null GUIDs
and duplicates are preserved. POSIX agents are rejected with 400 before any
mutation; Django's install view omits that guard. Known pre-send failures return
503 after the committed prune/approve; ambiguous publication returns 502 without
retry. Manual install does not set `patches_last_installed`.

The agent-token POST callback validates the complete scan before mutations,
updates the highest-ID existing GUID, creates eligible new updates, removes
stale uninstalled rows and prunes superseded versions in one transaction.
Installed rows are preserved by stale cleanup. Source-specific duplicate,
missing-KB and NULL-GUID behavior is covered. Strict scalar validation and
atomic rollback intentionally replace source partial writes on malformed data.
The superseded callback deletes matching GUID rows only for its bound agent.

Cleanup shares a PEP 440 parser with the pending-update job. The Django name
`LooseVersion` actually aliases `packaging.version.Version`. All 26 cleanup
comparisons and 128 scan/install/callback comparisons passed locally, including
the publish-to-callback flow. Focused flags are `--winupdate-supersedence-only`
and `--winupdate-execution-only --nats-url nats://127.0.0.1:54222`.

Effective policy and approval helpers are now implemented: fresh inherited
policies, agent overrides, transactional default creation with the appropriate
audit context, exact severity-based approval and approved GUID selection.
All 42 differential cases passed. Scheduled approval is available as the
`auto-approve-win-updates` one-shot job; scheduled install remains on Celery.

PATCH `/api/v3/winupdates/` now records per-GUID installation results, bound
to the authenticated agent. Success updates flags and the installation timestamp;
failure changes only the result. Supersedence cleanup is atomic with the update.
Strict boolean validation and missing-GUID 404 responses are deliberate safety
differences; repeated success refreshes the timestamp as in Django.
`--winupdate-results-only` verifies 34 contracts including rollback.
PUT `/api/v3/winupdates/` supports completion only when the effective policy
does not request a reboot. It atomically updates `needs_reboot` and prunes
superseded updates; reboot-required cases are completed by the reboot callback
(`--winupdate-reboot-only` 37) and the earlier 501 no longer applies.
`--winupdate-completion-only` covers 36 contracts. Mixed deployments must keep reboot-required completion on Django. Nothing
in this tranche changes production routing or schedules.

### Stored scripts

POST `/agents/<agent_id>/runscript/` supports remote `output="wait"`, `output="forget"`, `output="note"` and `output="collector"` with
`can_run_scripts` and agent scope. It expands snippets, request arguments and
environment values, honors the stored run-as-user override, and atomically
commits audit/history before its one NATS dispatch. Callbacks can therefore arrive
before the response. Missing-value diagnostics honor the freshly read debug
level. Unsupported lookup syntax/modes fail before writes or sending; failures
after dispatch retain the execution records and never trigger a resend.

Requested timeout is limited to 1–180 seconds, with the source +3-second agent
allowance and a 190-second HTTP budget. The existing 1 MiB NATS reply limit
still applies. `NUSHELL_ENABLE_CONFIG` defaults to false and must parse as a
boolean when set. `DENO_DEFAULT_PERMISSIONS` defaults to `--allow-all` when
absent; an explicitly empty value is preserved. The 74 execution comparisons
include explicit runtime overrides and an early real callback from a simulated
agent. Source timeout/natsdown false successes become HTTP 400; malformed replies
become 502. Server and email execution remain unsupported.

Focused suites: `--script-execution-only --nats-url nats://127.0.0.1:54222`,
`--script-callbacks-only`, and `--winupdate-policy-only`. CI includes them.
No production execution, routing change or deployment accompanied this tranche.

Async `forget` shares expansion, payload and committed audit/history with `wait`.
Its single publish has a 10-second budget; HTTP success confirms broker acceptance,
not execution. Known pre-send failures return 503, ambiguous delivery returns 502;
neither retries nor removes history. `--async-script-execution-only` with
`--nats-url` covers 49 contracts, including early/repeated callbacks and no subscriber.

The synchronous `note` mode saves the returned text unchanged as an agent note
with the initiating user as author; null becomes SQL NULL. Other reply types and
NUL characters return 502 without a note. Transport failures do not create notes;
a note insertion failure retains the committed execution history and never
resends the script. Opted-in callback-driven notes use the completion contract below.
`--script-notes-only --nats-url nats://127.0.0.1:54222` verifies 50 contracts.

Synchronous `collector` output writes to the agent, site or client selected by
the custom-field definition. Text, number, date and single-choice fields store
the trimmed string; multiple-choice fields split on commas, preserving empty
entries and internal spaces. Any nonempty checkbox string is true, including
`false`, matching Django. Choose the entire trimmed output or its last trimmed
line with the required boolean `save_all_output`.

Field/target validation happens before dispatch and is repeated under database
locks after the reply, with a five-second lock-wait limit. Changed definitions or tenant assignments are rejected;
failed local writes retain execution history and never resend the command.
Permissions follow the existing script permission and agent scope, including
parent site/client fields. Collector callbacks use the same conversion rules. Go serializes
collector writes, but mixed Django writers do not follow these locks and can
still create duplicate site/client values; existing duplicates are rejected.
Use `--script-collectors-only` with the local `--nats-url` for 173 contracts,
including simultaneous writes to absent site/client values and duplicate rejection.

### Alert snooze expiry and retention jobs

Three database-only Celery jobs are available as explicit one-shot commands:

```sh
go run ./cmd/scheduled-jobs --job unsnooze-alerts --dry-run
go run ./cmd/scheduled-jobs --job unsnooze-alerts
go run ./cmd/scheduled-jobs --job prune-agent-history --older-than-days 30 --dry-run
go run ./cmd/scheduled-jobs --job prune-agent-history --older-than-days 30
go run ./cmd/scheduled-jobs --job prune-resolved-alerts --older-than-days 30 --dry-run
go run ./cmd/scheduled-jobs --job prune-resolved-alerts --older-than-days 30
```

All use `DATABASE_URL`, support `--now` for an explicit RFC3339 clock, and report
eligible/updated counts as JSON. Unsnooze clears both snooze fields only for snoozed
alerts whose non-null deadline is at or before now, matching
`alerts.tasks.unsnooze_alerts`. History retention matches
`agents.tasks.prune_agent_history`: only rows strictly older than the cutoff are
deleted. The retention argument is required; zero explicitly deletes all past
history, while negative or out-of-range values fail. Dry-run only counts rows.

`prune-resolved-alerts` matches `alerts.tasks.prune_resolved_alerts`: only resolved
alerts whose original `alert_time` is strictly older than the cutoff are removed.
A recent `resolved_on` does not protect an old alert; null `alert_time` remains.
Associated Matrix deliveries are deleted, SNMP links are set to null, and native
SMTP/Matrix queue rows cascade. The same relationship cleanup serves API deletion.

Each execution is atomic with a 30-second timeout. Alert pruning locks batches of
up to 1000 IDs inside one transaction; locked alerts are skipped until a later run.
Any failure rolls back all batches and related changes. Dry-run counts all eligible
alerts, including locked rows; live counts reflect actual deletions. Concurrent
executions cannot count the same change twice. No new schema is needed.
These commands do not install schedules. Replace the corresponding Python
scheduler entries at handover; production scheduling has not been changed.
`compare_django.py --housekeeping-only --jobs-binary /path/to/scheduled-jobs`
checks 24 Django state, cutoff, dry-run, repeat, concurrency, invalid-input,
relationship cleanup, deferred-constraint rollback, locked-row and multi-batch cases.

### Inventory device profiles

Inventory profiles support list/detail and POST/PUT/PATCH under
`/qdt_inventory/profiles/`. As in Django, DELETE is not offered. Reads are scoped
to visible customer sites; writes require site-management permission and access
to every site of the customer. The customer of an existing profile is immutable,
and a profile assigned to assets cannot change its category. Updates require
`expected_version`; concurrent edits return 409 instead of overwriting changes.
Names are unique per customer, defaults accept bounded text fields, and profile
writes do not create asset audit events. `compare_django.py --inventory-profiles-only`
compares responses and stored records with Django in 97 contracts.

### Nameplate extraction

`POST /qdt_inventory/extract-nameplate/` accepts a multipart `image` for users
with site-management permission. It returns suggested manufacturer/model/serial,
MAC, manufacture date, notes and category fields; it never saves an asset.
The configured Open AI or MiniMax token and model come from existing global
settings. Calls use fixed HTTPS completion endpoints with a 60-second timeout,
no redirects and a bounded response. No provider SDK is added.

Uploads are limited to 10 MiB and must decode as JPEG, PNG, GIF or WebP; the latter
uses the official `golang.org/x/image/webp` decoder. A 40-megapixel ceiling and one
concurrent decode per process bound image allocation (up to roughly 320 MB for
16-bit PNG before HTTP buffers). Account for this memory requirement before
activation. Requests are limited atomically through Redis to ten per user per
minute; configure the shared cache through `DJANGO_CACHE_REDIS_URL`. Missing
Redis configuration or a cache failure prevents a provider call. Unlike Python's cache increment
race, parallel requests share one expiring counter. Mixed Python/Go deployment
uses separate counters, so hand over this route to one backend for a single limit.
Provider errors and outputs redact the configured token. Invalid/multiple JSON
objects, oversized responses and non-success HTTP statuses are rejected.

`compare_django.py --inventory-nameplate-only` uses mocked Python responses and
local Go HTTP/provider tests: 20 response/payload contracts plus Redis concurrency,
image-limit and transport safety checks. It does not send images or credentials to an AI
service. The existing 4 MiB limit for ordinary JSON requests remains in place;
nameplate/attachment upload routes allow the bounded multipart envelope.

### SNMP probe configuration

`GET/HEAD /qdt_snmp/probe/<agentid>/devices/` returns enabled devices assigned to
that probe at its site. The first site's `QDT SNMP Poller` task also owns devices
without an explicit probe assignment, matching Python. The response includes
SNMP communities because the polling script requires them, and is marked
`Cache-Control: no-store`.

Only an active, unexpired `X-API-KEY` with both username and key name equal to
`snmp-probe-<site-id>` can use this route. The account also needs site-read and
agent-scope permission; dashboard tokens and ordinary administrator keys do not
cross this boundary. `compare_django.py --snmp-probe-devices-only` checks
27 credential, role/site scope and device-assignment contracts. Configuration reads do not
provision a poller. The native setup endpoints below perform that work.

### SNMP history, counters and custom presets

`GET/HEAD /qdt_snmp/devices/<id>/readings/` returns measurements within `days`
(default 30, range 1–365), optionally filtered by an exact `metric` value.
`GET/HEAD /qdt_snmp/devices/<id>/counters/` returns the latest `months` of
`pages.total` counters (default 12, range 1–36). Monthly deltas use the full
series so the first returned month retains its baseline. Counter drops mark a
reset, missing months leave a gap, and neither becomes negative page usage.
Both routes enforce device-site permissions and preserve Django response shapes.

`POST /qdt_snmp/presets/` creates a custom preset and
`DELETE /qdt_snmp/presets/<id>/` removes one. Both require site management and
core-settings editing permission. Presets remain global configuration; built-in
presets are unchanged. Metric maps and thresholds are validated before saving.
Focused comparisons: `--snmp-history-only` (74 contracts) and
`--snmp-presets-only` (93 contracts).

### SNMP device discovery

`POST /qdt_snmp/discover/` runs the embedded release probe through the existing
NATS agent transport. It requires site management, script execution and access
to the selected site and probe agent. Masked communities are resolved only from
a device at that site and then revalidated. The request never expands supplied
arguments as server templates.

A shared Redis lease permits one active discovery per user. Token-checked cleanup
cannot remove a newer lease; the lease also expires if the API process exits.
Missing or unavailable Redis returns 503 before agent dispatch.
Agent execution is bounded to 120 seconds and the transport wait to 125 seconds.
The NATS decoder enforces its existing one-MiB response and 64-level nesting limits.
Community secrets are fully removed from audit data and parsed responses,
including map keys and escaped JSON content, instead of retaining Django's suffix.
The 55 contracts use mocked Django execution and an isolated NATS responder;
`--snmp-discover-only --nats-url nats://127.0.0.1:54222` never contacts a real probe.

### SNMP poller provisioning

`POST /qdt_snmp/sites/<id>/probe/` creates or repairs the site's poller. Its optional
`agent_id` selects an online agent at that site. `GET/HEAD/POST
/qdt_snmp/devices/<id>/probe/` reads or repairs a device's assigned probe. Device
create/update also provisions when an explicit probe is assigned or no site
poller exists; setup failures return `probe_warning` without losing the saved device.
Provisioning requires site management, script execution and access to the chosen
agent. The polling URL comes from configured `AGENT_API_URL`, never request headers.
Django Redis cache access is required to invalidate repaired service roles.

A site-locked transaction maintains a minimal login-blocked service identity,
a site-specific API key/KV value, the embedded release poller script, and its
five-minute task. Valid keys remain stable, expired keys rotate, and reserved
identities already used by other accounts are rejected. A shared script lock
prevents duplicates across simultaneous site setups; tests compare embedded bytes
with the Python probe source. Repair only accepts existing identities with an
unusable password, blocked dashboard login and the matching dedicated role.

No agent RPC runs inside the provisioning request. Windows installation uses
`sync-windows-tasks` (migration 009); Linux/macOS execution uses
`run-scheduled-tasks` (migration 010). Both jobs must be explicitly scheduled during
handover. Daily POSIX repetitions now honor the `5M/1D` interval rather than
running that poller only once daily. Minute claims prevent duplicate publication.
Windows rehoming and repairs with outstanding/uncertain claims return a conflict;
name-only remote deletion cannot safely remove a schedule another writer may recreate.
POSIX rehoming is allowed only without unresolved execution attempts.

`compare_django.py --snmp-provision-only` checks HTTP/DB parity, permissions,
credential isolation, repair and concurrency in 63 contracts (36 Django comparisons),
with no real agent execution.
`TRMM_SNMP_PROVISION_TEST=1 TRMM_SNMP_PROVISION_TASK_TEST=1 go test -race ./internal/httpapi -run 'TestSNMPProvision|TestSNMPDailyRepetitions'`
checks the identity/task transactions and scheduler boundaries independently.

### SNMP measurement ingestion

`POST /qdt_snmp/probe/<agentid>/devices/` uses the same dedicated probe credentials
and assignment rules. A poll accepts at most 1,000 devices, 64 metrics per device,
and validated switch snapshots with at most 256 rows per table. Measurements,
device state, threshold/unreachable alarm transitions and enabled notification
queues commit together. Device locks and an assignment recheck prevent stale
polls from writing to reassigned devices. Null readings are stored without
changing threshold alarms; absent metrics do not recover existing alarms.

Apply `migrations/011_snmp_alert_context.sql` before enabling native ingest.
Every newly raised alarm keeps its original site after recovery or device deletion.
Alert reads, lists, changes, bulk actions and reports enforce this origin in
addition to existing agent permissions. Client filters use the original site.
Deleting the original site leaves its alerts inaccessible, including to superusers;
the retained origin never becomes a global alert.
SMTP, Matrix and push use the existing opt-in delivery workers; Matrix uses the
SNMP device's explicit channels and supports recovery, SMTP sends only new alarms.
Workers recheck the original device/site before delivery. No Python notification
backlog is adopted; resolving an old alarm without native origin context does
not enqueue a native recovery notification.

`--snmp-probe-ingest-only`, `--snmp-ingest-validation-only` and
`--snmp-alert-scope-only` in `compare_django.py` cover lifecycle, serializer and
origin authorization contracts (49 lifecycle comparisons, 155 serializer vectors
and 109 origin authorization checks).
`TRMM_SNMP_NOTIFICATIONS_TEST=1 go test -race ./internal/httpapi -run TestSNMPNotificationsPostgres`
uses local transport mocks.
Native ingest rejects NUL strings before PostgreSQL and scopes agentless alarms
to their origin instead of reproducing the Python global push behavior.

### Inventory sources, imports and history

`GET/HEAD /qdt_inventory/sources/?site=<id>` lists visible site agents and SNMP
sources with their existing asset link. `GET/HEAD /qdt_inventory/from-agent/<agent_id>/`
and `/qdt_inventory/from-snmp/<id>/` return the linked visible asset. Asset history
at `/qdt_inventory/assets/<id>/history/` uses the same visibility checks and
50-row pagination, ordered by newest event first. Detailed asset responses include
reported agent hardware and switch interface/PoE data; list responses stay compact.
Agent detail reuses the existing report inventory builder without embedded assets.

`POST` to either source lookup lazily creates a linked asset, returning 201 for a
new record and 200 for an existing one. Agent links use the public string
`agent_id`; generated inventory numbers remain `PC-<numeric-pk>` or
`SNMP-<numeric-pk>`. This also corrects the Python reference's former numeric-agent
serializer mismatch. The source determines the initial name, category and serial;
existing manually maintained asset fields are preserved.

`POST /qdt_inventory/import/` with `{"site": <id>}` imports that site's sources and
returns `created`, `already_linked` and `conflicts`. Site-management permission is
required for writes. Each source is locked and rechecked; asset creation and its
history event commit together. Imports commit per source like Python, so a later
unexpected failure does not undo earlier successful entries. Database uniqueness
and source locks prevent duplicate assets during concurrent imports/creation.
Source creation and regular asset writes share validation and persistence helpers.

Use `compare_django.py --inventory-source-reads-only` and
`--inventory-source-writes-only` for response, permission, database, concurrency
and audit-rollback comparisons (700 read and 51 write contracts). The shared
report builder also passes its 144 existing topic contracts. The source serializer regression is covered
in Python's `qdt_inventory.tests.SourceSerializerTests`.

### Inventory CSV export

`GET/HEAD /qdt_inventory/export/` exports all visible matching assets with the
same site, profile, state, category and search filters as the asset list. The
semicolon-separated UTF-8 file includes a BOM, CRLF rows, German column names
and formula-injection protection matching Django. Related agents, SNMP devices
and profiles must also be within the caller's scope. Export does not paginate.
`compare_django.py --inventory-transfer-only` checks CSV bytes, headers, filters
and permissions against Django in 80 contracts.

### POSIX scheduled execution

`scheduled-jobs --job run-scheduled-tasks --dry-run` previews due Linux/macOS
TaskResults. Apply `migrations/010_scheduled_task_claim.sql` before use. Live
execution requires the existing `NATS_URL`, `NATS_USER` and `NATS_PASSWORD` and
publishes `runtask` after committing a durable occurrence claim and running state.
The job covers daily, weekly, monthly, monthly weekday, run-once and onboarding
schedules, resolving agent timezone with the core default as fallback. It keeps
Python's minute matching, 55-second lock guard and legacy month-week semantics;
daily/weekly intervals and missed-run catch-up are not added. Daily within-day
repetitions support positive M/H/D intervals and durations up to one day, including
the SNMP poller’s five-minute cycle. Like Python, it
does not filter offline or maintenance agents. Current effective policy assignment
is rechecked so stale TaskResults cannot dispatch removed tasks.

Recurring claims use the UTC minute, including both occurrences of a repeated
local minute at the autumn DST transition. Run-once/onboarding claims persist
across task edits and result resets; rearming requires reviewing actual execution
and explicitly reconciling the retained claim. Interrupted or ambiguous NATS
publication is never automatically replayed. Published means accepted by the
transport, not execution confirmed by the agent. Claim history grows by one row
per occurrence; safe retention requires a defined replay cutoff first.
Publications are currently sequential with a five-second transport timeout per
task and a ten-minute command deadline. Large fleets need measured throughput
validation before handover; bounded concurrency is the next step if a pass cannot
finish within the scheduling minute.

Run the command once per minute when handing over the Python
`core.tasks.scheduled_task_runner` schedule; never run both producers concurrently.
It does not install or switch production scheduling. The claim and
ambiguous-publication contract runs without Django:
`TRMM_TASK_SCHEDULE_TEST_DSN=postgresql://…@127.0.0.1:…/db go test ./internal/httpapi -run TestScheduledTaskClaims`
builds and drops its own `go_contract_*` schema. The older
`compare_django.py --task-schedule-only` contracts need the retired Python
backend.

### Windows task synchronization

`scheduled-jobs --job sync-windows-tasks --dry-run` previews effective task changes
for online Windows agents. The live command requires `NATS_URL`, `NATS_USER` and
`NATS_PASSWORD` for the existing agent transport. Task creation/update/removal uses
the Python scheduler payload and version gates, including the 2.6.0 minimum for
onboarding tasks. This installs agent-side schedules; it does not implement the
separate POSIX scheduled execution command described above.

Apply `migrations/009_windows_task_sync_claim.sql` before using this job. Each
change commits `syncing` and a persistent agent/task claim before NATS I/O. An
ambiguous reply leaves `syncuncertain` and retains its claim; later task edits or
restarts cannot automatically replay it because onboarding may already have run.
Retained claims are counted as `uncertain` on subsequent passes, even after a
task edit resets its sync status.
Verify the actual agent state before clearing a retained claim and resetting sync
state for reconciliation. Definitive agent errors retain the prior pending state.
A concurrent task edit wins over old completion. A native advisory lock prevents
competing reconciliation passes; no SQL transaction remains open during NATS I/O.
The UI displays both new states. Missing NATS fails before any claim.

Deletion of directly assigned tasks follows Python: acknowledged `pendingdeletion`
removes the task and its associated results/alerts, including related Matrix
deliveries and SNMP links. Shared policy-task deletion remains explicitly blocked;
a single agent acknowledgement must not remove a fleet-wide task definition.
Orphan removal is also pending: the agent protocol lists/deletes task names without
an execution generation or compare-and-swap check. A delayed deletion could remove
a recreated task. Safe migration requires coordinated exclusive writer handover
and name locking, or an agent-side revision check; Go claims alone cannot coordinate
an independently running Python writer.
Do not run the native and Python Windows sync producers concurrently. The Go
command does not install a scheduler or alter production agent tasks by itself.
`compare_django.py --windows-task-sync-only --jobs-binary /path/to/scheduled-jobs
--nats-url nats://127.0.0.1:54222` verifies 31 Django/NATS/claim contracts using
only the isolated local test broker.

### POSIX task synchronization

`scheduled-jobs --job sync-posix-tasks` implements the Linux/macOS branch of
`core.tasks.sync_scheduled_tasks`. It creates missing `TaskResult` rows with
`pending`/`synced` defaults for direct tasks and effective inherited policy tasks.
Existing results, output and running/deletion states are preserved. Like Django,
this includes disabled tasks and offline/maintenance agents; inherited tasks must
support the agent platform. `--dry-run` reports how many rows would be created.
All inserts commit together and concurrent invocations use the existing unique
agent/task constraint. No agent command is sent. Windows task installation is a separate command described above; actual
execution uses the separate `run-scheduled-tasks` command described above. Do not replace
the entire Python sync task with this POSIX-only command in a mixed fleet.

`compare_django.py --task-sync-only --jobs-binary /path/to/scheduled-jobs`
checks policy precedence, blocks, exclusions, platform support, idempotency,
concurrency and rollback against Django in 12 scenarios.

### Agent availability

`scheduled-jobs --job agent-availability --dry-run` previews a combined outage and
recovery pass; omit `--dry-run` to commit it. `--now` accepts an RFC3339 test clock.
It implements `agents.tasks.agent_outages_task` and the availability handling in
`core.tasks.resolve_alerts_task`: overdue alerts, dashboard visibility, duplicate
cleanup and online recovery for agents version 1.6.0 or newer. Maintenance and
unknown last-seen states are excluded as in Django. Each pass commits atomically
under a PostgreSQL advisory lock; competing passes report `already_running`.

SMTP/Matrix enqueueing remains opt-in through `QDT_EMAIL_DELIVERIES_ENABLED` and
`QDT_MATRIX_DELIVERIES_ENABLED`; apply migrations 006/004 respectively and run the
existing API delivery workers with matching flags. The CLI only commits outbox
work; it does not send mail or Matrix messages itself. `limited` counts agents
whose configured notification/action paths are not available (including SMS and
webhook/script actions). Recovery and periodic SMTP use current agent/template
settings. Unlike Python's cached agent template link, Go resolves the current
effective template directly; differential fixtures refresh Python's template cache
before comparing. Matrix deduplication permits first delivery after channel activation or
unsnoozing; existing Python delivery records are not adopted into the native queue.

Unlike callback-only queueing, this explicit sweep can enqueue currently overdue
open alerts that predate the Go deployment. Handover must stop the corresponding
Python producers before enabling the Go job and workers. Already-resolved history
is not replayed. Native recovery notices require the existing native Matrix
failure-delivery context. Production schedules and delivery settings are unchanged.

`compare_django.py --agent-availability-only --jobs-binary /path/to/scheduled-jobs`
compares state transitions with the actual Django tasks. The opt-in
`TRMM_AVAILABILITY_DB_TEST=1 go test -race ./internal/httpapi -run TestAvailability`
uses an isolated transaction/schema in the local test database for outbox rollback,
version boundaries and late Matrix channel activation; no external transport runs.

### SNMP reading retention

`scheduled-jobs --job prune-snmp-readings` replaces
`qdt_snmp.tasks.prune_old_readings`. It retains the fixed 90-day policy, including
readings belonging to disabled devices, and deletes only timestamps strictly
before the cutoff. Device records remain intact. `--dry-run` only counts rows;
`--now` supplies an RFC3339 test clock. `--older-than-days` does not change this
job's fixed retention policy. Python currently schedules it at 03:17 UTC daily;
no production schedule is changed by this implementation.

`compare_django.py --snmp-retention-only --jobs-binary /path/to/scheduled-jobs`
compares Django state, exact cutoff boundaries, timezone offsets, concurrent runs,
rollback and empty input in an isolated database.

### Inventory warranty and maintenance digest

Apply `migrations/007_inventory_digest.sql` after the Django inventory migrations.
The explicit one-shot command uses `DATABASE_URL` and the existing SMTP settings:

```sh
go run ./cmd/scheduled-jobs --job inventory-due-digest --dry-run
go run ./cmd/scheduled-jobs --job inventory-due-digest
```

The UTC digest includes overdue dates and the next 30 days, excludes retired and
disposed assets, and preserves the Python subject, sorted body and recipients.
Dry-run counts eligible entries without writing claims or sending email.
Missing mail configuration leaves entries eligible. API startup sends nothing.
Replace the Python `qdt_inventory.tasks.send_maintenance_due_digest` scheduler
entry at handover; do not run both schedulers. No production schedule was changed.

Native invocations commit per-asset/kind/date claims before SMTP to prevent
concurrent sends. Successful delivery updates the notified date only if it is
still current; a changed date becomes eligible again. Failed or interrupted claims
for the same date are not retried automatically: inspect `qdt_inventory_digest_claim`
and confirm the transport outcome before manually clearing an unsent claim.
This also covers an SMTP acceptance followed by a database completion failure.
Unlike Python's caught SMTP-error path, Go never marks a rejected message notified.

`compare_django.py --inventory-digest-only --jobs-binary /path/to/scheduled-jobs`
checks Django state and actual local SMTP content, missing configuration, dry-run,
parallel invocations, changed dates, SMTP rejection and transactional rollback.
The 12 contracts also cover stale completion and database failure after SMTP acceptance.

### Report delivery plans

`/qdt_reports/deliveries/` and its ID detail route support owner-scoped
list/detail/create/update/delete, report permissions, recipient validation and
Matrix channel selection. Saving recalculates the visible site scope and the next
daily, weekly or monthly occurrence. IANA timezones include spring gaps, the first
autumn occurrence and months without the requested day.

`compare_django.py --report-deliveries-only` compares responses and database state
across six owner/role contexts. Go tests verify 15 frozen timezone compatibility
vectors extracted from the retired Python implementation. Saving a plan sends
nothing; scheduled delivery is an explicit one-shot job:

```sh
go run ./cmd/scheduled-jobs --job send-due-reports --dry-run
go run ./cmd/scheduled-jobs --job send-due-reports
```

The command uses `DATABASE_URL`, a ten-minute run deadline and a two-minute limit
per report. `--now` accepts an explicit RFC3339 clock for isolated testing. Dry-run
only counts due plans. API startup does not start this worker. Replace the Python
`qdt_reports.tasks.send_due_reports` scheduler entry when handing scheduling over
to this command; no production scheduler has been changed.

The same job (not on `--dry-run`) also sends the weekly toner report: portal customer
admins with `go_service_contact.toner_report` receive a PDF of their client's printers
from Monday 07:00 Europe/Berlin on. A conditional update of `toner_report_sent_at`
claims each contact once per week before SMTP, so reruns and parallel workers send
nothing twice; a failed send is not repeated that week. Output: `toner_reports`.

Each due plan is claimed with `FOR UPDATE SKIP LOCKED`. Its next occurrence and
`sending` status commit before SMTP; old missed occurrences are not replayed.
Current active-owner/manage-report permissions and the entire original site scope
are checked from PostgreSQL before rendering. SMTP failures mark `failed` without
clearing the prior `last_sent_at`; failed or interrupted occurrences are not
automatically retried. A later scheduled occurrence remains eligible. Completion
cannot overwrite a newer attempt. Sent/failed notifications use enabled Matrix
channels and current bot tokens; Matrix failure never changes the email result.

`compare_django.py --report-worker-only --jobs-binary /path/to/scheduled-jobs`
compares all ten HTML attachments and delivery state against Django using local
SMTP, then checks parallel claims, rollback, skipped locks, interrupted claims,
SMTP DATA rejection and local HTTPS Matrix delivery. Go correctly records actual
SMTP transport failures instead of inheriting Python `send_mail`'s success return
after a caught non-test transport error.

The native `jobs.RenderReport` HTML renderer matches the Python renderer in 36
byte-for-byte reference cases, including all section combinations, topic tables,
grouped inventory, empty reports, recommendations and escaping untrusted values.
Go tests verify the frozen compatibility expectations captured before retiring
the Python generator. The scheduled worker uses this renderer for all ten templates.

Native previews and archives now support `software`, `low_ram`, `low_disk`,
`reboots`, `offline`, `printers` and `inventory` alongside the health/patch/issues reports. Topic metrics,
recommendations, missing-data counts, thresholds and ordering follow Django.
Software matching uses Unicode case folding, retains the source's first 5,000
matching rows before sorting and counts all matches. Disk data accepts both agent
layouts and rejects booleans, nonfinite and out-of-range percentages. Snapshot
float representations are preserved for subsequent HTML rendering.
`compare_django.py --report-topics-only` checks 144 preview/archive contracts,
including site restrictions, denied permissions, filters and over-limit inventory.

Printer reports stream counter/supply histories, reject volume calculations after
resets or invalid values, and retain actual measurement intervals. Supply trends,
staleness, device thresholds and scoped asset/profile details match Python. Future
readings are excluded, alerts are capped at 500 and computer-type filtering does
not exclude SNMP printers. No probe or printer is contacted while rendering.

Computer inventory includes system/network/hardware details, both Windows WMI
layouts and POSIX inventories, grouped per agent. Existing native hardware
property parsers are reused. Domain membership distinguishes unknown from false;
RAM/disk warnings respect the selected thresholds. Linked asset/profile fields
are included only within the current client and agent site. Empty and malformed
inventory values retain Python's unknown-value behavior.

### Asynchronous note completion

`output="note_async"` is an explicit Go extension; synchronous `note` is unchanged.
Apply `migrations/002_script_note_completion.sql` before enabling it. Without the
table the mode returns 501 before creating execution records or sending commands.
New histories and their pending completion marker commit before the one bounded
publish. Broker acceptance does not mean completion, and dispatch is never retried.

The callback binds token, URL, history and captured agent identity, then atomically
stores the result, a note authored by the agent-token user, and its completion.
The full accepted payload is compared as JSONB: identical redelivery returns 200
without writes, changed results return 409. Missing fields differ from explicit
null; object key order does not matter. Deleting the note preserves the completed
marker, so a replay cannot recreate it. Deleting history removes its marker.
Old histories are not inferred or backfilled; combined collector/note callbacks
remain unsupported. Run `--note-completion-only` with the local `--nats-url` for
14 schema checks and 24 end-to-end contracts.

Keep callbacks for these histories routed to Go during rollback or fence/drain
them first: Django ignores the marker and would create duplicate notes on replay.
No production migration, routing change or deployment has been performed.

Mobile push-token registration is implemented at `POST/DELETE /agents/push-token/`.
Both methods require authentication but no role permission, matching Django.
Registration atomically creates or transfers a unique token to the authenticated
account, preserves its creation time and resets an omitted platform to empty.
Deletion is scoped to that account; missing tokens are a successful no-op.
Token strings are preserved exactly. Invalid types, oversized strings and NUL
characters return 400 instead of Django's coercion or database errors. The Go
service can optionally deliver scoped Firebase notifications through the outbox
described below. Verify registration with
`tools/compare_django.py --push-tokens-only` and the usual test database/binary
arguments; the checks also run in the full comparison suite.

`internal/mailer` now provides native SMTP sending (20-second overall deadline,
context cancellation, verified implicit TLS on 465, mandatory STARTTLS for
authentication, CRAM-MD5/PLAIN/LOGIN, unauthenticated relays, Unicode headers and
PDF/HTML/plaintext attachments). `/core/emailtest/` uses the current database
settings and requires `can_edit_core_settings`; its successful message and
missing-configuration responses match Django. SMTP errors return a generic 400
and a secret-free application warning instead of exposing server replies.
No SMTP attempt is retried. A rejected recipient prevents DATA for the entire
message; a successful DATA acknowledgement remains successful if QUIT fails.
These are deliberate differences from Django's partial-recipient delivery and
its non-test error path, which can incorrectly report success after a failure.
Run `--email-only` in the
comparison harness for loopback-only Django/Go envelope and message checks.

Native check/task failure and recovery emails are opt-in with
`QDT_EMAIL_DELIVERIES_ENABLED=true`; first apply
`migrations/006_email_delivery_queue.sql`. Each callback commits its alert and
queue entry together. The worker claims one entry every five seconds, commits
`sending` before SMTP, and records `email_sent`/`resolved_email_sent` only after
successful acceptance. Current template recipients/sender, severity filters,
global notification flags, maintenance, snooze and alert state are rechecked.
Successful failure emails can recur on later callbacks after the template's
periodic interval; recovery is sent once. Pending entries expire after ten minutes.
No pre-existing alerts are scanned or backfilled.

Failed or abandoned `sending` rows require operator review and are never retried
automatically, including after restart: SMTP has no deduplication key. Inspect
`qdt_email_delivery_queue` for state, attempt/completion times and sanitized errors.
A crash after claiming can therefore lose a notification; a crash after SMTP
acceptance can leave it unconfirmed. Do not reset these states blindly. Current
settings are read at claim time; changes after that commit cannot revoke mail
already in flight. Keep one implementation responsible for a deployment's email
dispatch; the queue does not coordinate with Django Celery workers.

Deliberate differences from Python: snoozed/stale alerts are suppressed at claim,
failed SMTP is not marked sent, and task failures honor template sender/recipient
overrides (Python passes that template into the attachment argument by mistake).
`--alert-email-only` exercises actual callbacks, queue, worker and loopback SMTP,
comparing message content with Django. Agent availability uses the explicit sweep described above; SMS and remaining
action dispatch still require migration. Scheduled QDT reports and inventory digests are native
one-shot jobs described above. No production
mail has been sent during this migration.

### Mobile push delivery

Native push is disabled by default. To enable it, apply
`migrations/008_push_delivery_queue.sql`, set `QDT_PUSH_DELIVERIES_ENABLED=true`
and point `QDT_FIREBASE_CREDENTIALS_FILE` to a Firebase service-account JSON file.
Enabled startup rejects missing or malformed credentials. Credentials stay on the
server; OAuth RS256 assertions and FCM HTTP v1 use fixed Google HTTPS endpoints.
No Firebase SDK or additional dependency is required.

New visible check/task alerts and alerts created with `POST /alerts/` enqueue
push within their database transaction. Manual creation requires alert-management
permission; related agents/checks/tasks are also scoped. Agentless alerts can be
stored but are not pushed without an attributable site. Django's agentless-create
notification exception is deliberately fixed. Existing-alert edits do not enqueue
new pushes. `compare_django.py --alert-create-only` compares creation validation,
responses and stored fields in 43 contracts with Django, with its external push
signal disabled.
Hidden/internal availability alerts and historical alerts are not backfilled.
Unlike Python's broadcast, native push requires an active human token owner with
alert-read permission and access to the alert's site. The worker checks permissions,
registration ownership and site again before sending; resolved, snoozed or
maintenance alerts and expired entries are cancelled. An ownership change observed
before claiming cancels the queued notification; changes after the claim cannot
revoke a send already in flight. Notification text is limited
to 200 Unicode characters as in Python.

A committed `sending` claim precedes remote I/O. Interrupted or ambiguous sends
are not retried. Explicit 401/429/503 rejections use bounded delayed retries within
a ten-minute lifetime; only a confirmed FCM `UNREGISTERED` error removes the same
registration, with an ownership/token guard. Sent and failed queue state is retained
for inspection; do not blindly reset uncertain sends. Local TLS tests verify OAuth
signatures, request payloads, response handling and credential redaction. The
opt-in `TRMM_PUSH_DB_TEST=1 go test -race ./internal/httpapi -run TestPush` exercises
scope changes, concurrent claims, expiry and rollback in an isolated test schema.
The initial worker sends at most one message every five seconds per process;
large fan-outs can expire before delivery and require a bounded batch-draining
worker before enabling that volume. No real mobile notifications or production
credentials were used in migration tests.

## Remaining port

The earlier route audit contains historical gaps; completed sections above take
precedence. The Go backend is not yet a full replacement for Django.

1. Accounts and configuration: remaining authentication/header/settings
   compatibility, secret-key rotation, `/api/schema/` and swagger-ui. SSO and
   policy/template changes with agent cache refresh are native.
2. Agent lifecycle: wrapped EXE installers (501, external `EXE_GEN_URL` service),
   FreeBSD artifact (501), codesign POST with a valid token (501). Scoped bulk
   recovery is native behind `QDT_AGENT_RECOVERIES_ENABLED` (migration 036).
   Durable uninstall is opt-in via `QDT_AGENT_REMOVALS_ENABLED` (migration 037);
   sync DELETE remains the default. Server maintenance `reload_nats` regenerates
   the NATS auth include when `NATS_AUTH_CONFIG` is set.
3. Automation: Windows orphan task removal (policy task deletes leave scheduled
   tasks on agents; Python sync must keep running), remaining automatic
   dispatch and server-side script modes (`/ws/trmmcli/`,
   `/core/serverscript/test/`, `run_on_server`: 501 by design). Native check-triggered remediation already
   has an opt-in durable dispatch queue; it is not a complete scheduler.
4. Updates: timer handover for scheduled Windows installation and automatic agent
   updates (native one-shots). Manual scan/install, result ingestion and reboot
   completion are native. Client/site failing_checks badges use
   `refresh-client-site-checks` (live summaries; fixes Django early-break).
5. Domain extensions: SNMP scheduler handover and remote polling rehearsal; free EE
   Jinja/ORM/Plotly render still 501. Reviewed monthly PDF schedules use
   `cmd/legacy-reports` (migration 031); the other 28 EE reporting routes are native.
   QDT report templates, archives and scheduled SMTP/Matrix delivery are native.
6. Notifications/integration: opt-in alert SMS, webhook/script actions, scoped
   bulk recovery and durable agent uninstall are native (`QDT_SMS_DELIVERIES_ENABLED`,
   `QDT_ALERT_ACTIONS_ENABLED`, `QDT_AGENT_RECOVERIES_ENABLED`,
   `QDT_AGENT_REMOVALS_ENABLED`, migrations 032/033/036/037; see
   deploy/NOTIFICATION-WORKERS.md). Additional push-producing flows and MCP remain.
   Agent cmd/terminal WebSockets, AI chat and Matrix channels are native.
7. Operations: remaining Celery jobs and persisted schedules, install/update/
   backup/restore tooling, production-clone validation of keys and database,
   real-agent compatibility, worker supervision and verified cutover/rollback.

Each completed flow needs a comparison against Django, including authorization,
validation, serialization and side effects. Route registration alone does not
count as a port. Current tests do not establish full-backend compatibility.
