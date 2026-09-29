# Go migration workstreams — 2026-09-27

A bounded production management-API trial began on 2026-09-27, with automatic
rollback scheduled after 30 minutes. See [the operational record](deploy/PRODUCTION_TRIAL_2026-09-27.md).
Agent callbacks and Python schedulers remain in place; this is not full cutover.

| Area | Implemented | Remaining |
| --- | --- | --- |
| Agent runtime | Enrollment, scoped NATS credentials, telemetry, check/task callbacks; opt-in check remediation queue, POSIX task-result sync, scheduled execution and Windows task reconciliation | Shared policy-task removal and remaining automatic dispatch |
| SNMP | Device CRUD, discovery/scan, custom presets, measurement history/monthly counters, scoped probe configuration/ingest, transactional provisioning, alarms and retention | Scheduler handover and remote polling rehearsal |
| Reports | All ten QDT templates, archive creation/read/delete/comparison, delivery plans and SMTP/Matrix worker | Scheduler handover and production rehearsal; separate legacy reporting parity |
| Inventory | Assets, profiles, source lookup/import, detail/history, nameplate extraction, CSV export and encrypted attachments, warranty/maintenance digest | Production encryption-key validation |
| Notifications | SMTP transport, check/task and availability email queue, availability sweep, native Matrix queue and scoped mobile push for new check/task and manually created alerts | SMS, webhook/script actions and other push-producing flows |

Inventory DELETE is a new Go endpoint requiring `expected_version` in its JSON
body. Ciphertext attachment rows reside in PostgreSQL and are removed atomically
with the asset; the encryption key is never removed. Deletion audit remains.

## Next bounded work

- Local operations: the Docker image includes `qdt-rmm-jobs`; Compose exposes it
  as an explicit `jobs` profile with a one-shot SNMP retention dry-run default.
  Fresh databases include migrations 006–011 before application-role grants.
  Existing local Compose volumes initialized through 005 can use
  `docker/qdt-rmm/upgrade_database.py --apply` for transactional extensions and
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
- Windows orphan removal: blocked by name-only agent deletion without revision/CAS;
  coordinated writer handover/name locking or agent protocol support is required.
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
