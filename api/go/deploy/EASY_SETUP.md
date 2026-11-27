# Windows Easy Setup

Build `./cmd/windows-setup` for Windows amd64, sign the resulting PE with the QDT code-signing token and verify Authenticode, timestamp and revocation. The setup API is pinned at build time (`-X main.setupAPI=https://api.q-dt.de`). No credentials are embedded in the binary.

## Build and prepare a bootstrap

Configure the existing PFX or PKCS#11 signing variables from `docker/qdt-rmm/SIGNING.md`, then run from the repository root:

```sh
go run ./api/go/cmd/build-agents/main.go \
  --windows-setup-module api/go \
  --setup-api https://api.q-dt.de \
  --output /tmp/qdt-setup-release
```

This mode builds only the Windows amd64 bootstrap, requires signing, verifies the signed result and computes its SHA-256 afterward. It prepares `setup-<sha256>/QDT-Setup.exe` and `setup.json` together by renaming a staging directory. Failed compilation, signing or verification publishes nothing; existing setup directories are never replaced. The JSON contains the pinned API origin and matching `WINDOWS_SETUP_FILE`/`WINDOWS_SETUP_SHA256` values. It contains no enrollment credentials. The ordinary agent-release build remains separate.

Copy the prepared directory to the API host, preserve read access for the API service and set `WINDOWS_SETUP_FILE` to the deployed EXE's absolute path. Use the hash from `setup.json`, then restart the API and check an authenticated download. The builder prepares local files; it does not update the running API. Keep the previous file/hash pair for rollback. The output EXE must reach users through the authenticated installer endpoint so its downloaded filename contains the individual setup ID.

## Installation flow

Deploy migrations `047_agent_setup.sql` and `050_agent_setup_devices.sql` and grant the API database role SELECT, INSERT, UPDATE, DELETE on `qdt_agent_setup`. Configure `WINDOWS_SETUP_FILE` with the absolute path of the signed bootstrap EXE and `WINDOWS_SETUP_SHA256` with its SHA-256. Serve the bootstrap only through authenticated `POST /agents/installer/` with method `exe`, Windows/amd64 and the normal authorized site/type/options. The response bytes are checked against the configured hash and get `Content-Disposition: attachment; filename="QDT-Setup_<192-bit-random-id>.exe"`. CORS exposes this header. Apply migration 050 before deploying the API, then update the frontend.

### One EXE for multiple workplaces

In Add an agent, select the client, site, Windows amd64 and Easy Setup. Set **Maximale Geräteanzahl** (1–1000, default 1) and **EXE gültig (Stunden)** (1–720, up to 30 days, default 24). For example, 20 devices and 8 hours lets the same downloaded EXE enroll up to 20 agents at that site within eight hours of creation. Copy it with its complete filename to the target PCs and run it with administrator approval. Each registration receives independent agent credentials. A different site or agent type requires a separate EXE.

The installer request uses optional `max_devices` alongside the existing `expires` in hours. Omitting `max_devices` retains single-device behavior. The artifacts endpoint advertises `easy_setup_max_devices` and `max_installer_hours` (720); the updated UI permits multiple devices and extended validity only when the server advertises support. Older APIs retain a 24-hour UI limit. Extended validity applies to all installation methods; existing grants retain their original expiration. Migration 050 preserves consumed legacy grants as exhausted and leaves unused legacy grants limited to one device. Existing bootstrap EXEs understand this server-side change; multiple-device support itself requires no bootstrap rebuild or updates to installed agents.

The database stores SHA-256 of the ID, the installer scope, expiry and consumption timestamp. The raw ID exists only in the downloaded filename. Setup reads it, tolerating browser duplicate suffixes such as ` (1)`, and requests UAC elevation. It resolves the ID through HTTPS POST `/api/v3/setup/resolve/`; there is no ID in the request URL. The endpoint is rate limited and rechecks active user, current installation permission and authorized site. The enrollment token expires after at most ten minutes and remains bound to the grant. Renaming away the ID, expiration and reuse show a clear error.

The bootstrap downloads the current Windows client into a newly created directory under Program Files, verifies the hash and Windows Authenticode trust (including revocation), then invokes the normal installation flow with `-nomesh -silent`. The temporary directory is removed afterward. Child output is neither displayed nor persisted because it may contain credentials. The agent receives its own credentials during enrollment.

Before contacting the API or downloading an agent, the elevated bootstrap holds a machine-wide setup lock and checks both 32-bit and 64-bit registry views for existing agent configuration. A second setup or an already configured device stops with an actionable message. It never removes an existing installation. After the child installer exits successfully, the bootstrap checks the `tacticalrmm` service and allows up to 30 seconds for a pending start. Success means the local service is running; it does not assert that the dashboard has received a check-in. Registry, lock, UAC and service behavior still require validation on a real Windows device before release.

The bootstrap source now retries transient agent-download failures up to three total attempts, waiting one then two seconds. Network failures, interrupted transfers and HTTP 408/429/5xx qualify; partial files are removed before downloading again. Checksum failures, other HTTP errors and local file errors stop immediately. Enrollment itself is never retried automatically. This change requires rebuilding, signing and publishing the bootstrap with its new configured SHA-256; it does not require updating installed agents.

If setup resolution returns HTTP 429 or 5xx, its message asks the user to wait and restart the same EXE rather than create another grant. A server-side temporary failure does not consume the grant.

An atomic conditional UPDATE increments the grant's device counter inside the same database transaction as enrollment. It marks the grant consumed when the last slot is used. Concurrent enrollments cannot exceed the configured limit; failed enrollment rolls back its slot. A failure after successful enrollment still consumes a slot and requires checking the existing device before attempting another registration. Network-response-loss recovery is not automated. The grant expires after the selected one-to-720-hour interval even if slots remain. Possession of its filename ID authorizes installations at the selected site until expiry or exhaustion. Do not put setup filenames into public logs or tickets.

The existing resolve rate limit remains 30 requests per minute per source IP. Large groups behind one public IP may receive HTTP 429 and need to start the same EXE later within its validity period. No unlimited or permanent grants are issued.

The bootstrap is a separate executable: publishing it does not require rebuilding/updating installed qdt15 agents. Existing manual and script installation flows remain available. macOS/Linux continue using their existing installation flows.

## Production activation — 2026-10-20

Setup v1 SHA-256: `db975ae591ef767578aa493e00921573734e272637d5214f8a23e0d156bc3048`.
API artifact: `/tmp/qdt-easy-setup-1/api`; signed bootstrap: `/opt/rmm-go-trial/setup-v1.exe`.
Frontend: `/var/www/rmm/releases/qdt-web-easy-setup-20261020-r19`.
Rollback: `/var/backups/qdt-easy-setup-1/rollback.sh`; validation marker `VERIFIED`. Timer disabled after successful public checks.

Production nginx still forwards generic `/api/v3/` to the legacy API. An exact location for `/api/v3/setup/resolve/` now proxies to `http://127.0.0.1:18083`, matching the existing `/api/v3/installer/` and `/api/v3/newagent/` exceptions. The original API nginx configuration is included in the rollback backup.

Validated: native Windows cross-build; setup filename/response/hash/redirect tests; eight installer UI tests; production frontend build; isolated PostgreSQL expiry, inactive-user, one-time consumption, rollback and altered-artifact tests; signed download byte identity; public CORS filename header; grant resolution and replay rejection; published agent hash; OAuth and MCP policy unchanged. Public smoke grants were explicitly consumed afterward; no device was registered or installed.

A complete first installation on a fresh Windows device and UAC behavior have not yet been tested. Installed agents remain qdt15; Linux and macOS packages remain available unchanged.

## Multiple-device production activation — 2026-10-27

Later the same day, the scoped service also received the agent update endpoints and a newer binary. See [agent update repair](AGENT_UPDATE_RELIABILITY_2026-10-27.md) for the current hash, seven proxy routes and scheduled job overrides. The five installer routes and signed setup remain as described below.

Migration 050 is applied to the production `tacticalrmm` database. The updated installer API runs as `rmm-go-installer.service` on `127.0.0.1:18084`, binary `/opt/rmm-go-trial/installer-api`, SHA-256 `ec191aaa551526339a10c3fcd3e1ea0470b5dd85194814c11597cb46f8644413`. The service uses the existing authentication and release environment, with installer overrides in `/etc/rmm-go-installer.env`. Its task, notification, recovery, removal, telemetry and authorization-provisioning workers are disabled. Existing workers continue in their original services.

Nginx forwards exactly `/agents/installer/`, `/agents/installer/artifacts/`, `/api/v3/setup/resolve/`, `/api/v3/installer/` and `/api/v3/newagent/` to this service. Other API routes retain their previous target. The primary API binary remains SHA-256 `edf7b09fb9bfd1ff52aa0ec48e89ecdb543d01fa3a5478bd5e39b110690a71a9`. This isolates the installer update from unrelated unpublished changes in the local source tree. Future API deployments must account for these five route overrides.

Frontend release: `/var/www/rmm/releases/qdt-web-multisetup-20261027`. It preserves the prior production release and replaces only the installer component's controller and Vue-compiled render function in the public shared bundle `gW9Vg46l.js`, SHA-256 `a963bceb33728cbebe04715026f20d2b30128c10405feb43474d68c574a5c758`. The component comes from the updated `InstallAgent.vue`; the scoped artifact also passed controller validation and Vue server rendering. The ordinary source frontend build and all ten installer UI tests passed separately. Existing production cache-control remains `no-store` so a fresh page load receives the updated component.

Artifacts and deployment/public-check scripts: `/var/tmp/qdt-multisetup-20261027`. Rollback: `/var/backups/qdt-multisetup-20261027/rollback.sh`; the backup includes the original proxy configurations, primary API and a custom-format dump of `qdt_agent_setup`. Rollback restores the previous routes and frontend and disables the installer service; additive columns remain. The ten-minute rollback timer was stopped after verification, recorded in `VERIFIED`.

Public checks passed for a three-device/eight-hour grant, resolution with a remaining quota, exhaustion rejection, expiry despite unused quota, omitted-quota single-device behavior, invalid limits/durations, unauthenticated download rejection, unchanged signed EXE bytes, CORS filename exposure, installer scope/handshake, frontend byte identity and OAuth metadata. All three smoke grants were exhausted and expired afterward; no device was enrolled. Both API services, nginx and Caddy are active with no installer startup errors. An installation on multiple real Windows devices remains unverified. The signed bootstrap remains v1; the later local bootstrap improvements above were not part of this activation.


## 30-day validity production activation — 2026-10-29

New installers now accept 1–720 hours (30 days); the default remains 24 hours. The artifacts endpoint advertises `max_installer_hours=720`. Existing grants retain their original expiry. No database migration or new signed bootstrap was required.

Scoped service `rmm-go-installer` uses `/opt/rmm-go-trial/installer-api`, SHA-256 `bd28e67ffc5ba76a20c339aa331314401a55981169f4b90f970e4d0a6b5f8284`. The deployment uses the compatible pre-account-security source snapshot, applies the installer validity change, and restricts its router to the existing installer/update/preflight paths. `QDT_BACKGROUND_WORKERS_ENABLED=false` preserves the scoped service's worker isolation. The main API, API proxy routes, agent release and signed setup were preserved.

Frontend release: `/var/www/rmm/releases/qdt-installer30-20261029-v3`. Only `patch17-hIOSTmBQ.js` differs from the preceding providers release, SHA-256 `04a34fb991f89ab6ec6d53fbaf8e029bd6443ff3da1525ef7d106d46d8b34807`. Its computed duration is bound through Vue's options render argument. The rest of the production frontend is retained.

Artifacts and exact source archive: `/var/tmp/qdt-installer30-20261029-v3`; rollback and `VERIFIED`: `/var/backups/qdt-installer30-20261029-v3`. Source archive SHA-256: `dc237222094a679254a74b91d8def129f71c8429849d26389cc88261bd3eecf1`. Earlier attempts were rolled back after detecting incompatible unpublished authentication changes and a patch-only router in the archived snapshot.

Verified: isolated PostgreSQL 30-day expiry, 5-device quota and exhaustion/rollback tests; complete app route initialization; internal preview and public authentication enforcement; public frontend byte identity; authenticated browser shows qdt17, 720 hours / 30 days, maximum 720, and accepts five devices with an enabled download button. No production grant was created and no device enrolled. The automatic rollback timer and temporary preview were stopped after verification. Real multi-device Windows installation remains unverified.
