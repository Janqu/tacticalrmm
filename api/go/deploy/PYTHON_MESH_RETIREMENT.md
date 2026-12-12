# Python and Mesh Retirement Plan

Current Python runtime status: [production retirement, 2026-10-28](PYTHON_RETIREMENT_2026-10-28.md).
An agent-callback rollback had re-enabled uWSGI after the earlier cutover. That
remaining dependency is now removed with legacy-agent ticker compatibility,
native backup/restore verification, archived Celery work and masked Python units.

**Status (2026-12-13): completed.** Python was retired in production on
2026-10-14 (final state 2026-10-28). MeshCentral was fully removed on 2026-12-13:
server, database, vhost and mesh-sync worker are gone, all stages are done. The
plan below is kept as a historical record; open items and blockers in it are
obsolete. Current behaviour: VNC uses the Go remote proxy (guacd only for RDP),
the Linux installer never installs MeshAgent (`-nomesh`), `can_use_mesh` is the
generic remote-access permission, and `checkin_syncmesh` is still sent for older agents.

Original status: Python production cutover completed on `rmm.q-dt.de` on 2026-10-14;
MeshCentral retirement was in progress. This file consolidates the
Python-retirement notes with the MeshCentral-to-Go-agent migration.

Production now serves the application through `rmm-go-trial.service`. The
`rmm`, `daphne`, `celery`, and `celerybeat` units are disabled and inactive,
the Celery queue and unacked set were both empty at cutover, and all 16 native
Go timers are enabled. Keep the disabled units only as rollback material until
two successful native schedule cycles have been reviewed.

Related notes:

- [Python live check, 2026-10-05](PYTHON_RETIREMENT_2026-10-05.md)
- [Remaining Python, 2026-10-06](PYTHON_REMAINDER_2026-10-06.md)
- [Go scheduler handover](NATIVE-SCHEDULER-HANDOVER.md)
- [Go scheduler preparation](GO_SCHEDULER_PREPARATION_2026-10-05.md)

## Target Architecture

The final runtime should be:

- Go API for authenticated web, API, websocket, and agent callback traffic.
- Go scheduled jobs and workers for periodic server-side work.
- Go agent plus NATS/Agentbus for device-side work.
- Postgres as the application database.
- Frontend served as static assets behind nginx.

Python/Django/Celery and MeshCentral should become optional rollback/reference
components first, then removable components after native parity is proven.

## Cutover Gates

Python can be disabled when all of these are true:

- Public, frontend, and agent callback routes used in production are served by Go.
- Celery Beat producers have a Go job equivalent or are explicitly retired.
- Celery queues are drained and no Python-only consumer remains required.
- Local management commands needed for install, update, route checks, database
  upgrades, and agent builds have Go replacements.
- Legacy reporting usage has either migrated to native Go/QDT reporting or is
  intentionally unsupported with an operator-approved replacement.
- Production dry-runs and rollback files exist for the current deployment.

MeshCentral can be disabled when all of these are true:

- Remote terminal uses the Go-agent websocket path.
- File browsing uses the Go-agent `file_browse` path.
- Take Control / desktop sharing has a native Go-agent session path.
- WebVNC either has a native Go-agent tunnel or has been removed from the UI.
- Wake/recovery paths no longer require Mesh node IDs.
- Agent installation no longer installs Mesh by default.
- UI actions do not require MeshCentral login URLs.

## Current Native Go-Agent Capability Map

| Capability | Current Go path | Remaining work |
| --- | --- | --- |
| Terminal | `/ws/agent/:agent_id/terminal/:session_id/` with `terminal_*` Agentbus messages | NATS agent ACL permits terminal stream subjects; server uses internal wire session IDs; retire legacy iframe terminal after old agent versions age out |
| File browse/download | `/agents/:agent_id/files/` sends `file_browse`; `/agents/:agent_id/files/download/` sends `file_read` | Agent handlers added in `../rmmagent`; small downloads work through Agentbus, large/streaming transfers remain open |
| Process manager | `/agents/:agent_id/processes/` sends `procs`/`killproc` | Keep as native path |
| Services | Existing Go service read/write routes | Keep as native path |
| Registry | Existing Go registry routes send `registry_*` | Keep as Windows-only native path |
| Mesh health | Agent callback stores `mesh_health` | Legacy diagnostic only after Mesh removal starts |
| Take Control | `POST /agents/:agent_id/remote-control/session/` creates a user/agent-bound one-use ticket; `/ws/agent/:agent_id/remote-control/:session_id/` relays bounded frames and input over NATS | Deploy matching server and Windows agent builds, regenerate NATS ACL, then run a no-Mesh hardware smoke test |
| WebVNC | Go API now returns `vnc_available=false` fallback when no Mesh node exists | Build native VNC tunnel or retire WebVNC |
| WOL | MeshCentral path still exists | Mesh-less fallback publishes `wol_send` to an online Go-agent relay, preferring same LAN prefix from WMI IP/subnet inventory; add staging LAN smoke coverage |
| Recovery | Mesh reinstall/recover paths still exist | Online `tacagent` recovery publishes native Go-agent restart first; replace remaining Mesh repair/offline reinstall paths |

## Workstreams

### 1. Python Runtime Retirement

1. Reconfirm live service state before changing production:
   `rmm`, `daphne`, `celery`, `celerybeat`, nginx upstreams, and active timers.
2. Run the native scheduled-job dry-runs from `NATIVE-SCHEDULER-HANDOVER.md`.
3. Drain Celery queues and check broker topics before disabling producers.
4. Activate Go timers only after Python producers are confirmed stopped.
5. Keep the old Python tree as rollback/reference until two successful job cycles.

### 2. MeshCentral Retirement

1. Stop adding new Mesh dependencies:
   installers should allow agent-only enrollment and UI paths should prefer Go.
2. Complete native Go-agent feature parity:
   terminal, file browse, remote desktop, VNC/tunnel decision, WOL, recovery.
3. Convert UI actions from Mesh URLs to native routes.
4. Disable Mesh installation by default.
5. Run a cohort migration for agents without Mesh and agents with legacy Mesh.
6. Remove Mesh services, nginx routes, env vars, and Ansible/Docker templates.

### 3. Agentbus Protocol

Keep commands small and explicit. New command families should be read-only first,
then write-capable after audit and permissions are in place.

| Command | Direction | Status | Notes |
| --- | --- | --- | --- |
| `terminal_start` / `terminal_input` / `terminal_resize` / `terminal_kill` | Server to agent | In use | Interactive websocket bridge |
| `file_browse` | Server to agent | Server/UI added | Read-only; response `{path,parent,entries}` |
| `remote_session_start` | Server to agent | Implemented | Starts one native session on the addressed agent |
| `remote_session_input` / `remote_session_resize` | Server to agent | Implemented | Validated keyboard, mouse and display channel |
| `<agent_id>.remote.<session_id>` | Agent to server/client | Implemented | Bounded JPEG/PNG websocket frames and status messages |
| `remote_session_stop` | Server to agent | Implemented | Idempotent cleanup on explicit stop, disconnect or timeout |
| `wol_send` | Server to reachable peer agent | Agent/server same-site relay path added | Replace Mesh WOL after same-subnet selection and staging LAN validation |
| `agent_reinstall` / `agent_self_heal` | Server to agent | Missing | Replace Mesh recovery |

### 4. Deployment Cleanup

Remove only after feature gates pass:

- MeshCentral container/service and nginx mesh routes.
- Django/uWSGI and Daphne services.
- Celery and Celery Beat services.
- Python-only env vars and requirements from runtime images.
- Mesh installer defaults and Mesh health as required UI state.

## Validation Checklist

- Go route coverage report has no Python-only production routes.
- `go test ./...` passes for changed Go packages with isolated caches.
- Frontend runtime tests pass; full frontend suite failures are triaged.
- One staging agent without Mesh can use terminal and file browse.
- One staging Windows agent can use native remote-control replacement.
- One staging LAN can wake an offline device without Mesh.
- Recovery can restart/reinstall an agent without MeshCentral.
- Production cutover has rollback units, database backup, and service hashes.

### Native desktop deployment gate

Deploy the API, frontend and Windows agent as one release. Existing databases
must apply `038_remote_control.sql`; the Go upgrade command includes it and
verifies `agents_agent.remote_control` is `jsonb`. Regenerate the NATS include
and reload the broker before enabling the UI: every agent needs publish access
to its own `<agent_id>.remote.*` subjects. The nginx `/ws/` upstream must reach
the same Go API build as the session-ticket endpoint and preserve WebSocket
upgrade headers. Multiple different agents can stream concurrently; one active
desktop session per Windows agent is the intentional agent-side limit.

Production read-only audit on 2026-10-14: the database column and `/ws/` Go
proxy are present, but the installed API binary does not yet contain the native
remote-control websocket route and the generated NATS ACL lacks `.remote.*`.
Do not expose the native Take Control frontend there until both artifacts and a
matching Windows-agent cohort have been deployed and smoke-tested.

## Open Inventory

The detailed tables below are filled from parallel read-only audits.

### Python Blockers

| Area | File/route/command | Current function | Go replacement | Retirement note |
| --- | --- | --- | --- | --- |
| Django API shell | `api/tacticalrmm/tacticalrmm/settings.py`, `urls.py`, `wsgi.py`, `asgi.py` | DRF/Django app, middleware, routing, auth base | Partial | Go is the primary Compose API; keep Django only as reference/rollback until route coverage is complete. |
| Accounts/Auth | `accounts/urls.py`, `accounts/views.py`, Knox, TOTP, roles, API keys | Login, sessions, users, roles, API-key CRUD, Mesh permission triggers | Partial | Verify full account CRUD parity and replace Mesh permission producers. |
| SSO | `ee/sso/urls.py`, `ee/sso/*`, `django-allauth` | SSO providers, callback, account linking | Partial/unclear | Replace allauth or formally retire SSO before Django removal. |
| Agent API | `agents/urls.py`, `agents/views.py` | Agent CRUD, raw command, script, WMI, recovery, MeshCentral, WebVNC, registry, WOL, bulk | Large partial | Native remote control, staging verification for `file_browse`, WOL/recovery without Mesh, push/registry/bulk parity remain risky. |
| Agent callback API | `apiv3/urls.py`, `apiv4/urls.py` | Check-in, config, software, Windows updates, Choco, Mesh callbacks | Mostly | Go registers many callbacks; Mesh callbacks remain MeshCentral-coupled. |
| Checks/Tasks/Automation | `checks/urls.py`, `autotasks/urls.py`, `automation/urls.py` | Checks, task CRUD/run, policies, patch policy | Partial | Diff frontend workflows against Go CRUD/run coverage. |
| Clients/Sites/Deployments | `clients/urls.py`, `clients/views.py` | Clients, sites, deployments, installer generation | Partial | Go has bootstrap/installer/enrollment; deployment CRUD and old installer variants need signoff. |
| Core settings | `core/urls.py`, `core/views.py` | Settings, codesign, keystore, URL actions, schedules, AI, server status | Partial | Remove Python/Celery status fields or replace natively. |
| Legacy/EE reporting | `ee/reporting/urls.py`, `ee/reporting/tasks.py`, `qdt_reports/*` | Templates, assets, PDF/HTML rendering, schedules, email | Partial | Free Jinja/ORM/Plotly/WeasyPrint reporting is a blocker unless formally retired. |
| Inventory | `qdt_inventory/urls.py`, `tasks.py`, `attachments.py` | Assets, sources, attachments, digest | Partial | Verify attachment upload/download and import/export parity. |
| SNMP | `qdt_snmp/*`, `qdt_snmp/tasks.py` | SNMP devices, presets, provisioning, retention | Partial | Go probe/API exists; agent-side probe binary rollout must be confirmed. |
| Celery Beat | `tacticalrmm/celery.py` | Periodic jobs | Large partial | Use Go scheduler handover; drain queues before stopping Celery Beat. |
| Alerts/check task producers | `alerts/tasks.py`, `checks/tasks.py`, `autotasks/tasks.py`, `agents/tasks.py` | Email/SMS/Matrix, alert lifecycle, outage/recovery | Partial | Matrix/email queues exist in Go; SMS/Twilio and delayed recheck semantics need parity checks. |
| Scripts/Bulk tasks | `scripts/tasks.py`, `agents/tasks.py` | Bulk command/script, script-result email | Partial | Bulk history and email result behavior need parity. |
| Windows update tasks | `winupdate/tasks.py` | Auto-approve, scheduled install, bulk install/check | Yes/partial | Go jobs exist; final Django result comparison required. |
| Automation tasks | `autotasks/tasks.py`, `automation/tasks.py`, `core/tasks.py` | Windows task create/modify/delete/run, orphan cleanup, scheduled runner | Partial | Go jobs exist; remove or replace Django `.delay()` producers in views. |
| Maintenance tasks | `core/tasks.py`, `logs/tasks.py`, `checks/tasks.py`, `agents/tasks.py` | Retention, prune, clear faults, cache DB fields | Partial | Cut over destructive retention with dry-run counts first. |
| Mesh sync | `core/mesh_utils.py`, `core/tasks.py`, `cmd/mesh-sync` | MeshCentral accounts, permissions, device groups | Go sync exists, Mesh remains | Keep until native remote control is complete or Mesh is formally optional. |
| Django Channels/WebSockets | `agents/consumers.py`, `core/consumers.py`, `qdt_mcp/server.py` | Web terminal, streams, dashboard, MCP sockets | Partial | Native terminal exists; MCP and old Channels consumers must be checked before stopping Daphne. |
| Setup management commands | `core/management/commands/initial_db_setup.py`, `post_update_tasks.py`, `pre_update_tasks.py`, `create_*_conf.py`, `reload_nats.py` | Install, migration hooks, config files, NATS | Partial | Go `bootstrap`, `configure`, `upgrade-database` exist; install/update scripts must call them. |
| Mesh management commands | `initial_mesh_setup.py`, `check_mesh.py`, `sync_mesh_with_trmm.py`, `get_mesh_*` | Mesh init/sync/URLs | Partial | Remove only after Mesh becomes optional or native remote control lands. |
| Ops management commands | `reset_password.py`, `reset_2fa.py`, `delete_tokens.py`, `create_installer_user.py`, `run_all_tasks.py`, `server_maint_mode.py` | Admin CLI and manual job triggers | Partial | Build small Go CLI/API admin actions or explicitly retire commands. |
| Data/debug management commands | `load_chocos.py`, `load_community_scripts.py`, `find_software.py`, `bulk_delete_agents.py`, `update_agents.py`, `fake_agents.py` | Seed, maintenance, debug, agent updates | Partial | Port only production-needed commands; delete demo/test-only commands. |
| Old Docker | `docker/docker-compose.yml`, `docker/containers/tactical/entrypoint.sh` | Django backend, websockets, Celery, Celery Beat, init | No | Root `compose.yaml` is Go-first; archive/remove old Compose once unused. |
| Old Mesh Docker | `docker/containers/tactical-meshcentral/*`, Mongo | MeshCentral runtime | No/native pending | Keep until native remote desktop/WOL/recovery land or are retired. |
| Old nginx | `docker/containers/tactical-nginx/entrypoint.sh` | `uwsgi_pass`, `/ws/` to Django Channels, Mesh vhost | Partial | Prefer `docker/qdt-rmm/nginx.conf`; remove old templates when old Compose is gone. |
| Shell scripts | `backup.sh`, `restore.sh`, `update.sh`, `install.sh`, `troubleshoot_server.sh` | Calls `manage.py`, backs up Mesh/Django/nginx | Partial | Rewrite around Go config, SQL migrations, and optional Mesh. |
| Requirements | `requirements*.txt` | Django, DRF, Celery, Channels, uWSGI, Daphne, allauth, meshctrl, pandas, plotly, WeasyPrint | No while Python remains | Remove after runtime cutover; keep dev comparison tools separately if needed. |
| Python tools | `api/go/tools/*.py`, `api/go/deploy/staging/*.py` | Comparison tests, staging helpers, fixtures | Not runtime | Mark dev-only or port later; not a production blocker. |

Main Python blockers: Django route parity, Celery producers in views/models,
legacy reporting, SSO/allauth, Channels/MCP, ops management commands, old
Docker/shell paths, and MeshCentral for remote control.

### Mesh Blockers

| Feature | Files/routes | Current Mesh path | Go/native replacement | Next retirement action |
| --- | --- | --- | --- | --- |
| Take Control / remote desktop | `api/go/internal/httpapi/agent_meshcentral.go`, `GET /agents/:agent_id/meshcentral/`, `frontend/src/views/TakeControl.vue` | Builds MeshCentral login URL with `gotonode` and `viewmode=11` only for valid Mesh node IDs; otherwise returns Go-agent fallback metadata | No; Go-agent fallback only avoids blocking | Define native remote session protocol: `remote_session_start/input/frame/stop` over Go API plus Agentbus/WebSocket/WebRTC. |
| WebVNC | `api/go/internal/httpapi/agents_recovery.go`, `GET /agents/:agent_id/:port/webvnc/`, `api/go/internal/mesh/remote.go`, `frontend/src/views/WebVNC.vue` | `mesh.Cookie()` calls Mesh `getcookie`; UI opens `/novnc/vnc.html?...meshrelay...` | No; clean unavailable fallback only | Either replace with native remote desktop or build a Go-agent TCP/VNC tunnel with its own auth. |
| Remote Background terminal | `frontend/src/views/RemoteBackground.vue`, `TerminalManager` | Removed from this UI | Go-only websocket terminal | Verify live terminal against the production agent cohort; agents older than 2.11.0 must be updated. |
| Remote Background file browser | `frontend/src/views/RemoteBackground.vue`, `api/go/internal/httpapi/agent_file_browser.go`, `GET /agents/:agent_id/files/`, `GET /agents/:agent_id/files/download/` | Removed from this UI | Go-only Agentbus browse and small download path | Verify live NATS browse/download; add upload/delete/streaming only if required, with separate permission/audit. |
| Mesh-agent recovery | `agent_meshcentral.go`, `POST /agents/:agent_id/meshcentral/recover/`, `frontend/src/views/TakeControl.vue`, `AgentRecovery.vue` | Sends NATS `recover mode=mesh` through the Go-agent even when no Mesh node is stored | Legacy only; feature purpose is Mesh | Hide or retire as legacy Mesh repair. Build Go-agent `agent_health/self_repair/update` instead. |
| Tactical-agent recovery via Mesh | `api/go/internal/httpapi/agents_recovery.go`, `api/go/internal/mesh/command.go`, `api/go/internal/mesh/remote.go`, `AgentRecovery.vue` | Legacy fallback can send restart/install commands through MeshCentral when Agentbus is not configured | Partial; online agents use NATS `recover mode=tacagent` even if they still have a Mesh node; offline/broken-agent recovery still relies on Mesh/installer access | Finish Windows-native restart/reinstall semantics; offline recovery must use OS/service manager/installer or be unsupported. |
| Bulk recovery | `api/go/internal/httpapi/agent_recovery_queue.go`, `GET /agents/bulkrecovery/`, `frontend/src/components/FileBar.vue` | Queues `tacagent` only for supported platforms; worker prefers NATS/Go-agent and only keeps Mesh handling for old queued legacy rows | Partial | Add staging smoke coverage and retire legacy `mesh` rows after transition. |
| Wake-on-LAN | `api/go/internal/httpapi/agent_wol.go`, `POST /agents/:agent_id/wol/`, `api/go/internal/mesh/wake.go`, `AgentActionMenu.vue` | Uses Mesh when a valid node exists; otherwise sends native `wol_send` to an online same-site relay agent, preferring same LAN prefix from WMI IP/subnet inventory | Partial | Run LAN staging smoke tests before removing Mesh WOL. |
| MeshAgent installer/callbacks | `api/go/internal/httpapi/agent_mesh_callbacks.go`, `/api/v3/meshexe/`, `/syncmesh/`, `/meshhealth/`, `/:agentid/meshreinstall/`, `/:agentid/meshhash/` | Legacy routes can still find/download/report MeshAgent details | Partial; new Go installer commands are agent-only via `-nomesh`; standard installer uses `installui` plus a copied RMM token, optional Fyne build gives a native token-entry window; Go-agent reports `remote_control` separately | Mark Mesh routes legacy/disabled after old agents age out. |
| Mesh permission sync | `api/go/internal/mesh/sync.go`, `jobs.go`, `cmd/mesh-sync`, `go_mesh_sync`, `mesh.Enqueue()` in user/role/core/agent/sso/delete | Syncs TRMM users/rights into MeshCentral users/node links | Not needed once Mesh is gone | Make `can_use_mesh`/`sync_mesh_with_trmm` legacy; remove/no-op enqueue calls; delete `cmd/mesh-sync` and `go_mesh_sync` later. |
| Agent removal cleanup | `api/go/internal/httpapi/agent_remove.go`, `api/go/internal/mesh/remove.go`, `go_agent_removal.mesh_node_id` | Removes MeshCentral device after DB delete | Partial; NATS uninstall exists, Mesh cleanup is legacy | Mesh cleanup is skipped when `mesh_node_id` is empty; provide one-time old Mesh cleanup job, then remove `mesh` stage. |
| Core settings, roles, status | `core_settings.go`, `core_status.go`, `EditCoreSettings.vue`, `RolesForm.vue`, `SummaryTab.vue` | Mesh token/site/user/device group/sync settings; status checks `meshcentral`; role has `can_use_mesh`; UI shows Mesh health | Partial; permission can become remote-control permission | Hide/remove Mesh settings tab; migrate or rename `can_use_mesh` to `can_use_remote_control`. |
| Python legacy Mesh | `api/tacticalrmm/core/mesh_utils.py`, `agents/views.py`, `apiv3/views.py`, `core/tasks.py`, management commands | Python has parallel Mesh websocket actions, installer, sync, WOL, login URLs | No while Python routes remain active | Finish Go coverage, then shut down Python Mesh routes/tasks/commands. |
| Docker/Ansible/nginx/env | `docker/docker-compose.yml`, `docker/containers/tactical*/entrypoint.sh`, `docker/containers/tactical-meshcentral/*`, `ansible/roles/trmm_dev/*`, workflows | MeshCentral and Mongo are fixed services; init waits for Mesh; nginx routes Mesh host | No | Build no-Mesh deployment profile: no Mesh/Mongo, no `initial_mesh_setup`, no Mesh nginx vhost. |

Shortest realistic Mesh path: make terminal and file browser fully Go-only,
then remove WOL/recovery dependence, then build native remote desktop. Removing
Mesh before native remote desktop is ready would remove a major feature.

### Agentbus Gaps

| Function/protocol | Server/UI caller | Agent status | Smallest next patch |
| --- | --- | --- | --- |
| `terminal_start` / `terminal_input` / `terminal_resize` / `terminal_kill` | `ws_agent_terminal.go`, `TerminalManager.vue` | Handler exists in active `../rmmagent`; NATS ACL permits `{agent_id}.terminal.*`; API uses internal wire IDs | Live staging terminal smoke test, then remove Mesh terminal iframe. |
| `file_browse` / `file_read` | `agent_file_browser.go`, `RemoteBackground.vue` | Browse and small-download handlers added in active `../rmmagent` | Run live staging browse/download through NATS, then remove Mesh filebrowser iframe. |
| `remote_control_capabilities` / `health` | Take Control UI/API | Agent sends `remote_control`; Agentbus stores it; `GET /agents/:agent_id/meshcentral/` returns it; `GET /agents/:agent_id/health/` can query live Go-agent health | Use the capability to switch Take Control from legacy Mesh iframe to native UI when ready. |
| `remote_session_start` / `remote_session_stop` | Native Take Control replacement | Thin lifecycle exists; Agent replies honestly with `unsupported` until native desktop frame/input lands | Add audited session records and then frame/input transport. |
| `remote_session_input` / frame stream | Native desktop control | Missing | Choose bounded websocket frames or WebRTC; require per-session auth and cleanup. |
| `tcp_tunnel_start` | WebVNC replacement, if retained | Missing | Prefer retiring WebVNC into native desktop; otherwise allow only explicit local ports with audit. |
| `wol_send` | `agent_wol.go` replacement | Agent handler and same-site relay publish path added; relay selection prefers same LAN prefix when inventory has IPv4/subnet | Live LAN validation. |
| `recover mode=tacagent` / self-heal | Agent recovery without Mesh | Native publish path is preferred for online agents; Agent handles local service restart on supported OS paths | Finish Windows-native restart/reinstall semantics and live staging validation. |
| `agentupdate` | `agent_versions.go` | Handler exists in active `../rmmagent` | Keep URL/hash verification tests. |
| `uninstall` | `agent_remove.go`, `agent_writes.go` | Handler exists in active `../rmmagent` | Make Mesh cleanup optional when `mesh_node_id` is empty. |
| `procs` / `killproc` | `agent_processes.go` | Handler exists in active `../rmmagent` | No Mesh blocker. |
| `winservices` family | Service read/write routes | Handler exists in active `../rmmagent` | Keep native path; Mesh-service restart buttons remain hidden when no Mesh. |
| `registry_*` | Registry read/write routes | Handler exists in active `../rmmagent` | Fix payload decoding for non-string registry values or constrain server payloads with tests. |

Main Agentbus blockers: add remote-control session protocols, tighten WOL relay
selection to same subnet, then run live staging smoke tests without Mesh.

### Deployment Cutover Items

| Service/config | Current role | Go target | Cutover action |
| --- | --- | --- | --- |
| Root `compose.yaml` | Go API, jobs, NATS, Redis, Postgres, web | Primary container stack | Keep as target stack; legacy env names like `DJANGO_CACHE_REDIS_URL` can be renamed later. |
| `api/go/Dockerfile` | Builds Go API/bootstrap/jobs/report/backup binaries | Primary runtime image | Use for production Go deployment. |
| `docker/qdt-rmm/nginx.conf` | Proxies static frontend, API, and websockets to Go/NATS paths | Primary nginx config | Replace old Django/Mesh nginx entrypoint config. |
| `frontend/nginx.conf` | Static frontend only | OK behind edge proxy | Keep paired with edge/API proxy. |
| `docker/docker-compose.yml` | Starts Django, Channels, Celery, MeshCentral, Mongo | Legacy/rollback | Archive or remove only after Go route and Mesh gates pass. |
| `docker/containers/tactical/entrypoint.sh` | `manage.py`, uWSGI, Celery, Uvicorn, Mesh wait/init | Legacy | Stop using in target deployments; Go bootstrap must cover productive init. |
| `docker/containers/tactical-meshcentral/*` | MeshCentral and Mongo runtime | Legacy until remote parity | Remove last, after native desktop/WOL/recovery are ready or retired. |
| `docker/containers/tactical-nginx/entrypoint.sh` | Django Channels and Mesh vhost routing | Legacy | Replace with Go nginx config after old compose is retired. |
| `install.sh` / `update.sh` | Bare-metal Python/Django/Celery/Mesh installer/updater | Not cutover-ready | Rewrite around Go bootstrap/configure/upgrade or mark legacy. |
| `ansible/roles/trmm_dev/*` | Python, Django deps, Mesh DB/service, NATS setup | Legacy role | Replace instead of patching piecemeal. |
| Scheduler handover docs/env | Go scheduled jobs and worker flags | Target ops path | Run dry-runs, drain Celery, then enable Go timers/workers. |
| `qdt-backup-monitor.service` | Go backup monitor | Target binary, stale env path | Normalize env path away from trial directory before production use. |
| `api/go/deploy/staging/*.py` | Staging helper scripts, some Mesh setup | Dev-only helper | Not a runtime blocker; port or retire after cutover. |
| Optional compose overlays | Attachments/MDM secrets for Go API | Keep | Verify host permissions for mounted key/credential files. |

Deployment order: standardize on the Go compose/image/nginx stack, enable Go
scheduler/workers after dry-runs, drain and stop Celery/Django/Daphne, then
replace old Docker/Ansible/install/update paths. Mesh stays until native remote
desktop, WOL, and recovery decisions are finished.
