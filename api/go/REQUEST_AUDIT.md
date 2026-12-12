# Frontend and agent request audit

## Follow-up implementation

2026-09-26: SNMP HTTP routes now include native device discovery, custom preset
writes, measurement history/monthly counters, probe provisioning/configuration
and measurement ingestion with scoped alarms. PostgreSQL/Redis/NATS contracts use
isolated fixtures; this does not constitute production scheduler handover or a
live probe rehearsal. The original missing-route findings below remain historical.

2026-09-24, subsequent rounds: native taskrunner callbacks, SNMP device CRUD,
inventory asset/attachment CRUD, report configuration CRUD and archived run
reads/comparison are now registered. Matrix check/task delivery uses an opt-in
native outbox (migration004), disabled in the local stack. Attachment access
requires the original Fernet key; local integration tests use disposable keys.
See `MIGRATION_WORKSTREAMS.md` for remaining gaps. These updates do not imply
that SNMP polling, report delivery or all automation scheduling are complete.

2026-09-24: scoped installer generation, NATS credential synchronization/reload,
telemetry ingestion and agent configuration/startup/software callbacks have also
been added. Original missing-route lists below are historical. Installer EXE
wrapping and agent task contracts remain incomplete (MeshCentral provisioning is obsolete: removed 2026-12-13).

Native check interval, due-check and forced-check delivery plus result ingestion
are implemented at `/api/v3/{agent}/checkinterval/`, `checkrunner/`, `runchecks/`
and PATCH `/api/v3/checkrunner/`. Results are bound to the authenticated agent
and effective assigned checks; evaluation, history and dashboard alerts use Go.
External notifications and remediation dispatch remain incomplete and produce
an explicit migration limitation header and diagnostic entry when applicable.

Verified locally with the real Linux ARM64 agent and PostgreSQL 18: a disposable
disk check transitioned failing → passing, created then resolved its dashboard
alert and stored both history entries. Reproduce with
`QDT_CHECK_SMOKE=1 python3 api/go/tools/live_agent_container_smoke.py`.
The temporary check, results, alerts, container and secret config are removed;
the labeled test agent remains for inspection. Production and api2 are unchanged.

The local proxy now preserves `/api/v3/` and `/api/v4/`. Run
`go run ./api/go/cmd/check-routes/main.go` from the repository root to verify the
callback authentication boundaries and frontend routing.

Native GET/POST `/api/v3/installer/` and POST `/api/v3/newagent/` are implemented.
Enrollment requires installation permission and site access; agent, account,
token, patch policy and audit are committed atomically. PostgreSQL integration
tests cover scope denial, duplicate registration, token ownership and rollback.
The findings below record the original audit; these three method/path entries
are no longer missing. Installer generation, NATS provisioning and telemetry
have since been verified with a real Linux agent in an isolated Docker container.
Mesh setup is obsolete (MeshCentral removed 2026-12-13).

Scope: local QDT RMM Docker stack, 2026-09-23. Production and api2 were not
changed. HTTP observations are distinct from source inspection. No agent
commands, installations, updates or authenticated agent callbacks were executed.

## Additional frontend HTTP checks

Authenticated GET requests through localhost:8088:

| Path (after frontend `/api` prefix) | Status |
| --- | --- |
| `/qdt_inventory/assets/?page=1` | 200 |
| `/qdt_inventory/options/` | 200 |
| `/qdt_inventory/profiles/` | 200 |
| `/qdt_inventory/sources/` | 404 |
| `/qdt_inventory/export/` | 404 |
| `/qdt_reports/options/` | 200 |
| `/qdt_reports/configurations/` | 200 |
| `/automation/policies/` | 200 |

InventoryManager also calls asset detail/history, from-agent, import and profile
writes. `internal/httpapi/inventory_reads.go` only registers the three list/options
routes above. These other operations are missing by source inspection; no fake
asset ID was used to confuse a missing object with a missing route.

Previously confirmed frontend 404s: `/clients/deployments/`,
`/core/ai-chat/sessions/`, `/qdt_reports/deliveries/`, `/reporting/assets/`,
`/reporting/assets/all/`, `/reporting/assets/download/`, `/reporting/queryschema/`.

## Agent HTTP contracts

Sources: sibling `rmmagent/agent` directory. Parameters below are placeholders.
The following method/path combinations are used by the agent but have no route
registered in the current Go API:

| Methods | Path | Caller |
| --- | --- | --- |
| GET, POST | `/api/v3/installer/` | install.go |
| POST | `/api/v3/meshexe/` | install.go (removed 2026-12-13) |
| POST | `/api/v3/newagent/` | install.go |
| POST | `/api/v3/checkin/` | svc.go |
| GET | `/api/v3/{agent}/config/` | svc.go |
| GET | `/api/v3/{agent}/checkinterval/` | checks.go |
| GET | `/api/v3/{agent}/runchecks/` | checks.go |
| GET | `/api/v3/{agent}/checkrunner/` | checks.go |
| PATCH | `/api/v3/checkrunner/` | checks.go |
| GET, PATCH | `/api/v3/{task}/{agent}/taskrunner/` | agent.go |
| POST | `/api/v3/software/` | agent_windows.go |
| POST | `/api/v3/choco/` | choco_windows.go |
| POST | `/api/v3/syncmesh/` | agent.go (removed 2026-12-13) |
| GET | `/api/v3/{agent}/meshreinstall/` | agent.go (removed 2026-12-13) |

These callbacks ARE registered in Go (not end-to-end agent verified):

- POST/PATCH/PUT `/api/v3/winupdates/`
- POST `/api/v3/superseded/`
- PATCH `/api/v3/{history}/{agent}/histresult/`
- PATCH `/api/v4/{agent}/{pending_action}/chocoresult/`

### Proxy defect, independently confirmed

`docker/qdt-rmm/nginx.conf` strips `/api/` for the frontend. The agent itself
already includes `/api/v3/` or `/api/v4/`. Its callback therefore reaches Go as
`/v3/...` or `/v4/...`, which does not match the registered route.

Unauthenticated GET probes (callbacks require authentication before handling):

| Public path | Status |
| --- | --- |
| `/api/v3/winupdates/` | 404 |
| `/api/api/v3/winupdates/` | 401 |
| `/api/v3/1/audit-no-agent/histresult/` | 404 |
| `/api/api/v3/1/audit-no-agent/histresult/` | 401 |
| `/api/v4/audit-no-agent/1/chocoresult/` | 404 |
| `/api/api/v4/audit-no-agent/1/chocoresult/` | 401 |

The 401 proves the route/authentication boundary is reached, not callback success.
Fix the proxy routing for agent prefixes; do not change agents to double `/api`.

## NATS: source/configuration findings

- Agent `setupNatsOptions` authenticates with agent ID and agent token. Docker
  NATS currently only configures the service user `qdt-rmm`. Agent credentials
  are not provisioned. Do not distribute the service credential as a workaround.
- Agent defaults to TLS WebSocket port 443, path `natsws`. Local stack exposes
  HTTP port 8088, proxy path `/api/natsws`. It is not a ready agent endpoint.
- In agent.go, nonempty `ac.NatsProxyPath` and `ac.NatsProxyPort` are never copied
  into their local variables; only empty-value defaults are assigned. Custom
  overrides therefore do not take effect in this code.
- `checkin.go` publishes agent telemetry through NATS. The Go service currently
  implements outgoing request/reply and publish in `internal/agentbus`; there is
  no persistent telemetry subscriber in the application sources. Running a NATS
  broker alone does not store incoming inventory/heartbeat messages.

## Priority

1. Correct proxy routing, then implement installer/enrollment and agent identity.
2. Provision scoped NATS authentication and implement telemetry ingestion.
3. Implement config/check/task contracts and remaining callback ingestion.
4. Complete frontend inventory/reporting mutations and exports.

This is a request compatibility audit, not a claim of a complete migration or
a successful installed-agent integration test.
