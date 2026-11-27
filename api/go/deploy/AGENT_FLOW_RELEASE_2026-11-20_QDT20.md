# qdt20 Flow and agent release — 2026-11-20

The production agent channel points to `2.11.1-qdt20` at
`https://rmm.q-dt.de/rmm-custom/agents/9f24dbafb6e6/2.11.1-qdt20/`.
The previous qdt18 channel is saved at
`/var/backups/qdt20-release-20261120/agent-release.env`.
The qdt19 directory remains immutable but is not the active channel: its macOS
files lacked a Developer ID signature. Do not select qdt19 for updates.

The qdt20 Windows clients and Inno updates were signed with the QDT USB token.
Both macOS binaries were signed with Developer ID Application
`9N49DX4T3L`, hardened runtime, and Apple timestamps. Strict local `codesign`
verification passed. The public release gate verified all eight downloads,
Windows signatures and revocation lists, and byte-identical installer/update
payloads for both Windows architectures. The gate does not check macOS code
signing; verify that separately for subsequent releases.

Migration `072_automation_flows.sql` is applied. The previously missing additive
`056_remediation_outbox.sql` through `058_remediation_outbox_alerts.sql` were
applied in one transaction; `cetvwjar` received read/write rights on the new
status table. The service desk and callback
units use `/opt/rmm-go-trial/flow-api-qdt19` with
`QDT_AUTOMATION_FLOWS_ENABLED=true` through
`96-automation-flows.conf` drop-ins. The service desk listens on `18085`, the
callback API on `18086`; their port files are `/etc/rmm-go-flow-service-desk.env`
and `/etc/rmm-go-flow-callbacks.env`. Task dispatch is disabled only in the
service desk process because the primary API already owns it. nginx routes
`/automation/flows/` and `/automation/flow-runs/` to `18085`. Public unauthenticated
Flow reads return `401` with `x-qdt-api: go-automation-flows`; unauthenticated
checkrunner PATCH returns `401` on the callback process.

The existing automatic-update job ran once after activation: 633 selected,
129 due, 129 published, zero failed or uncertain. The subsequent inventory
showed 87 Windows, 41 Linux, and one macOS agent reporting qdt20. One Windows
pilot still reported qdt19; qdt19 Windows executables were signed and verified.
Other agents follow the existing eligibility and hourly update schedule.

Rollback the agent channel by copying the saved environment file above to
`/etc/rmm-go-trial-agent-release.env` and restarting `rmm-go-trial.service`,
`rmm-go-installer.service`, and `rmm-go-callbacks.service`. This changes future
downloads, not agents already updated. The previous service desk and callback
binaries remain at their original paths. To disable Flows, remove only the two
`96-automation-flows.conf` drop-ins and the two Flow nginx locations, validate
nginx, reload systemd, and restart the two scoped services. The prior nginx
configuration is saved at `/var/backups/qdt19-flow-20261120/rmm.conf` for comparison.

Flow editing and actual device actions were not exercised with an authenticated
technician session in this release. Flow step and trigger workers did not log
errors during the release check.

## Flow Designer UI update

On 2026-11-20, the main frontend was rebuilt with five additional Flow
templates and guidance for selecting a device, check, or manual task before
validation and publication. The selected alarm check fills an empty recheck
step. The eight frontend Flow tests and production build passed. The release
`/var/www/rmm/releases/qdt-web-flows-20261120` contains the prior webroot plus
the rebuilt main frontend; the service desk index is byte-identical to the
previous release. nginx serves the new index and Flow bundle; unauthenticated
`https://api.q-dt.de/automation/flows/` returns 401 as expected. The previous
nginx configuration is saved at
`/var/backups/qdt-flow-ui-20261120/frontend.conf`; restore it, validate nginx,
and reload nginx to revert the frontend. No authenticated Flow run was started.

## Step-by-step debug rollout

The `073_automation_flow_debug.sql` migration was applied on 2026-11-20. The
service desk now executes `/opt/rmm-go-trial/flow-api-debug-20261120` through
`97-flow-debug.conf`. nginx serves
`/var/www/rmm/releases/qdt-web-flow-debug-20261120`. The prior frontend config
and Flow-run table schema are in `/var/backups/qdt-flow-debug-20261120`.
Rolling back the service requires removing that drop-in, reloading systemd,
and restarting `rmm-service-desk`; restore the saved frontend config and reload
nginx to roll back the UI. The additive database migration can remain in place.
The isolated PostgreSQL test run covered start, debug pause, continue, wait,
manual confirmation, abort, and single-device validation. The public continue
endpoint returns 401 without authentication. A live UI check exposed a misplaced
debug checkbox; the corrected frontend is served from
`/var/www/rmm/releases/qdt-web-flow-debug-ui2-20261120`, with its previous nginx
config in `/var/backups/qdt-flow-debug-ui2-20261120/frontend.conf`. The
authenticated production test flow `Debug-Test ohne Aktion` remained inactive
and used only a manual start and one-second wait. Run #1 was suspended for
offline `ws11`; version 2 targeted online `WIN-KGMKC09LDL8` in `#Test-QDT`.
Run #2 paused after the successful start step, continued on technician input,
and finished successfully after the wait step. No ticket, notification or
device action was part of that graph.

## Flow queue and pause schema — 2026-11-22

Applied migrations `078_automation_flow_queue.sql` and
`079_automation_flow_pause_request.sql` together in one transaction to the
production `tacticalrmm` database on `rmm.q-dt.de`. The table contained three
terminal runs; the queue migration updated zero infinite deadlines. Verified
the `pending` status constraint, queue index, non-null `pause_requested` column
with `false` default, and the API role's update permission. This was a schema
change only; no API binary was deployed.

## Flow pause API rollout — 2026-11-22

Built the current Go API for Linux amd64 (`CGO_ENABLED=0`, stripped) and
deployed the SHA-256-verified binary
`/opt/rmm-go-trial/flow-api-pause-20261122`
(`f68de3fc7ef08158a3304997965b8e4f927ae5d2f9c03c032efef64e030e285b`).
`rmm-service-desk` and `rmm-go-callbacks` now execute this same binary through
new, separate systemd drop-ins. The service-desk MCP write allowlist includes
`pause_flow_run`; its prior entries are retained. The previous drop-ins and
binaries remain in place. To roll back, remove
`/etc/systemd/system/rmm-service-desk.service.d/zzzzzz-flow-pause-20261122.conf`
and `/etc/systemd/system/rmm-go-callbacks.service.d/97-flow-pause-20261122.conf`,
run `systemctl daemon-reload`, then restart both scoped services. Their prior
unit definitions are saved under `/var/backups/qdt-flow-pause-20261122/`.

Both processes were confirmed active from `/proc/<pid>/exe`. Local and public
unauthenticated Flow reads and the new pause route returned 401, as did the
callback checkrunner route. No service errors appeared in the ten-minute
journal check. The three pre-existing Flow runs remained terminal. Five unused
October test binaries under `/var/tmp` were removed before rollout to recover
about 288 MB. The root filesystem still reported only 357 MB free after the
rollout; this needs separate capacity cleanup. The full local `go test ./...`
suite passed after rerunning with loopback access; no authenticated production
Flow was started.
