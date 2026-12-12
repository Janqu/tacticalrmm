# Go migration workstreams — updated 2026-10-02

Production status update: [live Python inventory, 2026-10-05](deploy/PYTHON_RETIREMENT_2026-10-05.md).
The implementation notes below describe this source tree and its historical
checks, not the current production routing or the newer production-staging tree.

A bounded production management-API trial began on 2026-09-27, with automatic
rollback scheduled after 30 minutes. See [the operational record](deploy/PRODUCTION_TRIAL_2026-09-27.md).
Agent callbacks and Python schedulers remain in place; this is not full cutover.
The work recorded for 2026-10-02 below is local only: nothing was deployed, and no
production system, real agent, IdP, SMTP server or MeshCentral was used.

| Area | Implemented | Remaining |
| --- | --- | --- |
| Agent runtime | Enrollment, scoped NATS credentials, telemetry, check/task callbacks; opt-in check remediation queue, POSIX task-result sync, scheduled execution and Windows task reconciliation; check reset/resetall/csbulkrun, task run, script test/download, software uninstall; agent bulk actions/maintenance, recover, webvnc; agent PUT/DELETE, notes POST, MeshCentral POST/recover, codesign POST/PATCH; WebSockets `/ws/agent/<id>/cmd/` and `/terminal/<session>/`; mesh callbacks (meshexe/syncmesh/meshreinstall/choco) and client deployments CRUD; winupdate reboot completion, task and combined collector/note callbacks, legacy note adoption, script `output=email` via the SMTP queue (migration 027); immediate NATS credential revocation on agent/user delete; `remove-orphaned-tasks` name sweep + UI maintenance | Remaining automatic dispatch; production timer enablement |
| Automation/policy | Checks/tasks writes, policy and alert-template writes, policy task run/status; client/site/core/alert-template changes enqueue `go_policy_sync` (migration 034); `scheduled-jobs --job sync-policy-cache` reconciles | Celery retired 2026-10-28; policy sync runs from its own `deploy/systemd/qdt-rmm-policy-sync.timer` (deliberately not in `native-schedules.sh`) |
| Core/accounts | Core status/v2 status, clearcache, webtermperms, schedules CRUD, urlaction run/test, smstest (Twilio, stdlib); SSO providers/settings and OIDC flow (go-oidc); Matrix channel list/create/PUT/history; scoped `/agents/bulkrecovery/` (`QDT_AGENT_RECOVERIES_ENABLED`); opt-in durable uninstall (`QDT_AGENT_REMOVALS_ENABLED`) | `/api/schema/` and swagger-ui; `/ws/trmmcli/`, `/core/serverscript/test/` and `run_on_server` (501, no interpreters in the image, would expose API secrets); FreeBSD agent artifact and wrapped EXE installers (501, external `EXE_GEN_URL` service); codesign POST with a valid token (501, would push upstream builds); beta/v1 API (not requested) |
| AI | AI chat, sessions and `openai/generate` with 45 tools and `internal/cmdsafety` | Live provider rehearsal |
| EE reporting | 28 routes: CRUD, assets, import/export, query schema; reviewed monthly PDF adapter (`cmd/legacy-reports`, migration 031, history PDF replay) | Preview (html/plaintext/debug) and analysis render natively: gonja Jinja, goldmark Markdown, ORM DSL subset with user scope and column allowlist. Still 501: PDF, template run/email; Plotly charts and model properties rejected. Only fingerprint-matched schedules are delivered |
| SNMP | Device CRUD, discovery/scan, custom presets, measurement history/monthly counters, scoped probe configuration/ingest, transactional provisioning, alarms and retention | Scheduler handover and remote polling rehearsal |
| Reports | All ten QDT templates, archive creation/read/delete/comparison, delivery plans and SMTP/Matrix worker | Scheduler handover and production rehearsal; EE reporting rendering (see above) |
| Inventory | Assets, profiles, source lookup/import, detail/history, nameplate extraction, CSV export and encrypted attachments, warranty/maintenance digest | Production encryption-key validation |
| Notifications | SMTP transport, check/task and availability email queue, availability sweep, native Matrix queue and scoped mobile push; SMS test (Twilio); opt-in alert SMS queue + webhook/script/server actions (migrations 032/033, flags default false) | Celery retired 2026-10-28; flags are per-environment (`deploy/callbacks.env.example`); remaining push-producing flows |
| Scheduled jobs | One-shots: resolve-pending-actions, auto-approve-win-updates, send-due-reports, inventory-due-digest, housekeeping, SNMP/backup retention, task sync/execution, availability; install-scheduled-win-updates, agent-auto-update, resolve-alerts, refresh-client-site-checks (replaces cache-db-fields badges), core-maintenance | Done: native timers own all schedules since 2026-10-28 ([PYTHON_RETIREMENT_2026-10-28.md](deploy/PYTHON_RETIREMENT_2026-10-28.md)) |

Inventory DELETE is a new Go endpoint requiring `expected_version` in its JSON
body. Ciphertext attachment rows reside in PostgreSQL and are removed atomically
with the asset; the encryption key is never removed. Deletion audit remains.

## Route coverage and 2026-10-02 verification

`tools/compare_route_coverage.py` (with `tools/routedump`) compares Django routes,
including HTTP methods, against the runtime Go routes: 346 of 365 match. The other 19
are artifacts (Django views mapped to two URLs; allauth paths live under
`/_allauth/...`) except `/api/schema/` and swagger-ui, which are not ported.

Differential suites (all passing locally, `tools/compare_django.py` flags unless
named): `--agent-actions-only` 539, `--agent-bulk-only` 99, `--core-actions-only` 107,
`--matrix-channels-only` 116, `--ai-chat-only` 184, `--checks-tasks-writes-only` 199,
`--policy-alert-writes-only` 140, `--agent-writes-only` 65, `--core-only` 161,
`--client-writes-only` 346, `--winupdate-reboot-only` 37, `--script-email-only` 7,
`--scheduled-maintenance-only` 35; `tools/compare_ee_reporting.py` 248;
`tools/compare_sso.py`.

New configuration: `SSO_API_BASE_URL`, `REPORTING_ASSETS_BASE_PATH` (Compose volume
`reporting-assets`, nginx internal `/assets/`), `REPORTING_QUERY_SCHEMA_FILE`,
`CERT_FILE`/`MON_TOKEN` (status), `QDT_EMAIL_DELIVERIES_ENABLED` (script email).
New Go dependencies: `coreos/go-oidc/v3`, `golang.org/x/oauth2` v0.36.0, `go-jose/v4`.
Migration 027 (`027_agent_callback_completion.sql`) is registered in `compose.yaml`
and `api/go/cmd/upgrade-database/main.go`. The frontend gained the
`/account/provider/callback` route.

Known issues: the script-callbacks oversized-Content-Length contract expects 413
but fasthttp returns 408 (pre-existing, unreachable behind the 11 MiB BodyLimit);
frontend lint config is broken and `vue-tsc` errors are pre-existing.

## Next bounded work

- Scheduler handover, per job: the five new one-shots
  (install-scheduled-win-updates, agent-auto-update, resolve-alerts, cache-db-fields,
  core-maintenance) need the Django beat entry disabled and a timer at the same
  cadence; environment `DJANGO_CACHE_REDIS_URL`, `AGENT_ARTIFACT_BASE_URL`,
  `LATEST_AGENT_VER`. Not performed.
- EE free Jinja render still open; reviewed PDF adapter is in-tree (`legacy-reports`).
- Windows orphan task removal: native job ready; enable timer after Celery drain.
- Policy sync: enable `sync-policy-cache` timer after Celery `cache_agents_alert_template` drain (job ready; not in native-schedules.sh).

- Local operations: the Docker image includes `qdt-rmm-jobs`; Compose exposes it
  as an explicit `jobs` profile with a one-shot SNMP retention dry-run default.
  Fresh databases include migrations 006–011 before application-role grants.
  Existing local Compose volumes initialized through 005 can use
  `go run ./api/go/cmd/upgrade-database/main.go --apply` from the repository root for transactional extensions and
  grants; its default preview does not connect to the database. No recurring
  scheduler or production handover is installed.
- Documents: verify the original encryption key and its backup on the restored
  production clone. Native routes and limits are tested; no production key was read.
- Reports: owner-scoped delivery CRUD and timezone/DST next-run calculation are
  implemented and compared with Django. Archive creation/deletion is native.
  The explicit `scheduled-jobs --job send-due-reports` command now claims schedules
  transactionally, rechecks current owner/site permissions and sends SMTP plus
  best-effort Matrix notices. Production scheduler handover remains unperformed.
  All ten report templates now work in previews and
  archives, including grouped computer inventory; 144 Django topic contracts cover
  filtering, permissions, WMI/POSIX data and stored snapshots.
  Native HTML rendering is implemented; 36 reference cases compare its output
  byte-for-byte with Python, including grouped inventory and HTML escaping.
  Ambiguous SMTP send outcomes must not cause blind retries.
- Inventory: `scheduled-jobs --job inventory-due-digest` sends the native warranty/maintenance
  digest after committed per-date claims (`007_inventory_digest.sql`). Date edits
  rearm reminders; ambiguous SMTP outcomes require manual review before retry.
  Python scheduler handover remains unperformed.
- Housekeeping: native `unsnooze-alerts`, `prune-agent-history` and `prune-resolved-alerts`
  one-shot jobs match Django state in 24 contracts, including exact cutoffs, dry-run,
  concurrency, related delivery cleanup, locked rows and complete transaction rollback.
  Retention must be explicit; scheduler handover remains unperformed.
- Availability: explicit `agent-availability` sweep handles outage/recovery and queues
  SMTP/Matrix with existing opt-in workers. SMS and webhook/script actions remain
  limited. Existing open overdue alerts can be enqueued at handover; no historical
  resolved backlog is replayed.
- Task sync: `sync-posix-tasks` creates missing effective Linux/macOS task results
  atomically. `sync-windows-tasks` installs/updates direct and inherited tasks and
  removes direct tasks with durable uncertain-outcome handling. Shared policy-task
  deletion remains open. POSIX `run-scheduled-tasks` uses migration 010 and durable
  per-occurrence claims before NATS publication; 48 Django/NATS/claim contracts
  pass, and ambiguous outcomes never replay. Windows synchronization
  requires migration 009; 31 Django/NATS/claim contracts pass.
- Nameplate extraction: native bounded image validation and fixed Open AI/MiniMax
  transport, atomic Redis rate limit and 20 local Django response/payload contracts
  plus Go safety/concurrency checks.
  No asset writes or real AI calls in tests; 40MP and one decode per process cap
  decoded image memory at roughly 320 MB for 16-bit PNG before HTTP buffers.
- SNMP probe configuration: dedicated site API-key GET/HEAD serves only assigned
  enabled devices; 27 Django contracts pass. Native ingestion is covered below.
- Windows orphan removal: native `remove-orphaned-tasks` job and
  `/core/servermaintenance/` `rm_orphaned_tasks` implement the Django name sweep
  (listschedtasks + delschedtask). Same name-only semantics; no automatic retry of
  ambiguous publishes. Enable via `native-schedules.sh` after Celery drain.
- SNMP ingest: atomic measurement/state writes and threshold/unreachable alarm
  transitions, strict DRF-compatible validation, durable origin-site authorization
  (migration 011), and existing opt-in SMTP/Matrix/push queues. Native workers
  never adopt Python alarm notification backlogs.
- SNMP provisioning: native site/device repair and automatic setup on device writes;
  minimal site identities, stable/rotated API keys, embedded script and five-minute
  tasks commit atomically; 63 provisioning contracts pass. Existing Windows/POSIX
  jobs perform installation/execution.
  Unsafe Windows rehoming and ambiguous attempts remain explicit conflicts; no
  name-only schedule deletion is sent. POSIX daily repetition now honors 5M/1D.
- SNMP UI routes completed: native measurement history/monthly page counters,
  custom preset create/delete, and device discovery through the embedded probe
  payload and existing NATS transport. Discovery uses a per-user Redis lease,
  validated scoped credentials and redacted audit/results. The focused suites pass
  74 history, 93 preset and 55 discovery contracts. Live probe rehearsal
  remains unperformed; all remote execution contracts use isolated mocks.
- SNMP retention: `prune-snmp-readings` implements fixed 90-day cleanup with
  nine Django/state/concurrency contracts; production handover remains open.
- Alerts: SMS and webhook/script actions. Native Matrix check/task delivery
  is implemented but disabled by default; only local mock transport was tested.
- SMTP transport and `/core/emailtest/` are native Go now. TLS, authentication,
  attachments and cancellation use the standard library. Local SMTP tests and
  Django endpoint/message comparisons pass. Check/task alarm and recovery emails
  now use an opt-in committed SMTP queue (`006_email_delivery_queue.sql`,
  `QDT_EMAIL_DELIVERIES_ENABLED`). Report delivery is now native through the
  scheduled-jobs command; availability now feeds the native queue through its explicit sweep.
  No production mail was sent.
- Push: opt-in scoped outbox (`008_push_delivery_queue.sql`) and Firebase HTTP v1
  transport for new visible check/task and manually created site-bound alerts.
  Native POST /alerts/ reuses relation permissions and commits push atomically;
  43 creation contracts and the HTTP/outbox rollback test pass.
  Local TLS/DB tests only; no real push.
- Inventory export: native scoped UTF-8 CSV with Django-compatible filters,
  quoting, BOM and formula protection; 80 Django byte/header/scope contracts pass.
  Source imports and lazy agent/SNMP asset creation are native; source locks and
  atomic asset/history writes protect concurrent calls. Agent links use the public
  string ID, correcting the former Python source-serializer mismatch.
- Inventory reads: source lists and linked assets are scoped; history uses 50-row
  pagination. Full agent/switch details reuse existing report inventory logic.
  700 read and 51 write contracts pass, as do the existing inventory CRUD and
  144 report-topic regressions. Empty/Unicode/underscore page values use the
  corrected common Django-compatible pagination helper.
- Profiles: native create/detail/update, optimistic versions and full-customer
  site scope; 97 Django/response/database contracts pass. DELETE remains unsupported
  as in Python.
- Production rehearsal: isolated restored production database + attachment key,
  existing-agent/NATS/Mesh compatibility and rollback verification before cutover.

Native task and check callbacks explicitly report unavailable external actions.
Saving an SNMP device attempts native poller setup when needed; setup errors return
a warning while preserving the saved device.
