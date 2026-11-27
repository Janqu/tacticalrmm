# Web publication and agent qdt18 candidate — 2026-11-17

## Web: published and verified

Release `qdt-web-20261117` is live for the complete RMM frontend, isolated Service
Desk and customer portal. It includes the subsequent portal login UX update.
The frozen source and build outputs are under
`/tmp/qdt-agent-web-20261117/web-source`, `portal` and `service-desk` locally.

TypeScript validation and all 503 frontend tests passed. One stale inventory
navigation test still expected inline links in MainLayout; it now checks the
existing RmmNavigation component used by that layout. No production navigation
implementation was changed to satisfy that test.

The rollout copied the current webroots, atomically overlaid the new files and
retained production env-config.js. Existing documentation, remote-background and
patch-management entry points were preserved. A scoped mjs location supplies the
JavaScript MIME for the PDF worker. The live Monaco and PDF workers returned HTTP
200 with JavaScript MIME. Existing versions remain intact for rollback.

Public acceptance verified 280 files plus main login/inventory/reports routes,
both Service Desk routes and the customer portal. Browser inspection confirmed
the RMM login and the portal availability message. Checksums for 29 protected
files and eight API service PIDs were unchanged. The agent channel, database and
mail configuration were unchanged; no customer messages were sent.

- Release/manifest: `/var/tmp/qdt-web-20261117/` on host alias `rmm`.
- Backup/acceptance: `/var/backups/qdt-web-20261117/`.
- Manual rollback: `python3 /var/tmp/qdt-web-20261117/rollout.py rollback`.
- Automatic rollback timer: inactive after `VERIFIED`.

Portal email delivery and Microsoft identity remain unconfigured. This publication
does not activate them or approve any customer domains.

## Agent qdt18: published and verified — 2026-11-18

The active channel is now `2.11.1-qdt18`. Both LATEST_AGENT_VER and
AGENT_ARTIFACT_BASE_URL point to the immutable release directory
`https://rmm.q-dt.de/rmm-custom/agents/9f24dbafb6e6/2.11.1-qdt18/`.
The Easy Setup file and checksum were preserved. Previous release URLs remain
available. No forced fleet update was dispatched; the existing hourly automatic
update schedule was restored after the Windows pilot passed.

All eight final artifacts passed the public release gate: manifest equality,
local and full public-download hashes, Windows trust chains and extraction of
both Inno packages proving exact client payload identity. Both Windows Support
UIs were signed before embedding, then their enclosing clients and updaters were
signed with the pinned QDT certificate and DigiCert RFC3161 timestamps. The
working official timestamp URL is http://timestamp.digicert.com; its HTTPS port
refused the initial connection. Token PIN files were deleted after signing.

Linux amd64 was executed only for version verification on the server. Both
macOS artifacts passed strict Developer ID signature verification and macOS
arm64 executed its version command. macOS notarization was not performed.
The prior agent, Support UI and API builder race tests passed.

Windows pilot W11TESTER-1 was read before changes, then updated through the
normal public update API (queued=1, skipped=0, deferred=0). Windows verified both
public EXEs with Authenticode, timestamp, pinned publisher and hashes. After
installation its service was running, its installed client hash matched the
published qdt18 client, its signature was valid and fresh check-ins reported
qdt18. Other platforms and Windows 386 were not installed on real hardware.

## Update dialog and protected rollout

The public versions endpoint now returns qdt18. The rollout status failure was
an integration gap: the scoped installer API router excluded existing rollout
routes, nginx forwarded them to the older primary API, and the rollout table
and minute timer were absent. The deployed compatible installer source now
allows only the additional rollout paths; those exact paths are proxied to
18084. Existing authentication and administrator checks remain in force.
The additive agent-rollout.sql migration was applied with ownership matching
agents_agent. The existing agent-update-jobs binary already supports rollout
and its update gates, so it was preserved. The new minute timer uses that binary
and the existing shared release environment. The existing pending-action and
hourly update jobs were retained. There is no active staged rollout plan.

Authenticated public checks verified versions, empty rollout status (HTTP 200)
and installer artifact version; all three reject unauthenticated requests.
The scoped router test confirms rollout routes require authentication and
unrelated account routes remain unavailable. Rollout waves, pause/fallback,
manual update and pending-action tests passed with the race detector against
an isolated PostgreSQL container. Native scheduler tests also passed.
The primary API, scheduler and Easy Setup binary hashes were unchanged.

The daemon interruption left the initial acceptance unfinished, so its rollback
timer restored qdt17 while the pilot remained safely on qdt18. After recovery,
the pilot installation and current server state were checked again before
reactivation and immediate acceptance. The recovery rollback timer is stopped.

- Release artifacts, manifest, gate log and exact scoped source archive:
  `/var/tmp/qdt18-release-20261118/` on host alias rmm.
- Exact scoped source archive SHA-256:
  `1ac88852f728da8893a7bdee89192a5811cb83b963e1a65ad7e739ff9fb8c10c`.
- Acceptance and backups: `/var/backups/qdt18-release-20261118/`.
- Acceptance markers: ACCEPTANCE.json and VERIFIED.
- Manual rollback: `/var/backups/qdt18-release-20261118/rollback.sh`.
  It restores channel, installer API and proxy, and pauses update timers. It does
  not downgrade already updated devices or remove immutable releases/table.
- Temporary build and PostgreSQL test containers are stopped.

The dialog response was verified through its authenticated API; a fresh visual
inspection of the user's browser was not performed. Remote desktop, backup and
all other agent features were not re-exercised as part of this release.
