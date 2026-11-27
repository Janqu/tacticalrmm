# Live device status — 2026-11-06

Active on https://rmm.q-dt.de. Device rows and the open agent summary receive status
and last-contact updates without replacing the list, selection, filters or tabs.
The existing `dashboard.agentcount` WebSocket message now includes an `agents`
snapshot every ten seconds. Each snapshot reauthenticates the token and reapplies
`can_list_agents` and client/site scope. Status uses the existing agent heartbeat
and offline/overdue thresholds; ten seconds is the UI update interval, not an
instantaneous physical reachability guarantee. Reconnect supplies a new snapshot.

The frontend patches existing reactive rows in place. A late HTTP list/detail
response cannot overwrite a newer heartbeat already received from the stream.
An old counts-only server remains compatible with the updated frontend.

## Production deployment

- Standalone command: `api/go/cmd/dashboard-live`; no other API workers or routes.
- Service: `rmm-go-live-status.service`, loopback `127.0.0.1:18089`.
- Binary: `/opt/rmm-go-trial/dashboard-live-20261106`.
- Binary SHA-256: `642560069ba37d2f387da4a20b515491803cbb0de3ead60599cb32fb6d41705c`.
- Only `GET /ws/dashinfo/` is routed to this service by nginx. Anonymous requests
  return 401 with `X-QDT-API: go-live-status`. `/healthz` is local; unrelated API
  routes return 404 from the scoped service. The primary management API is retained.
- Frontend release: `/var/www/rmm/releases/qdt-live-status-20261106`, derived from
  `qdt-windows-directstart-20261104`. Only `tools1-patch17-D1zpoUh6.js` and
  `tools1-patch17-BDLBw-Xj.js` differ. Assets retain existing no-store headers.
- Store bundle SHA-256: `dc7b4bf8c4eaaad63f45e745ea8f490b096005745b9b663ed1564276a3235b4f`.
- Summary bundle SHA-256: `79e651af61685bed6f2dcf50db399b6bc659b1406a0e5944fe9d211ce6db5256`.
- Scoped UI build script: `live-status/build-ui-patch.mjs`; guarded installation:
  `live-status/install-20261106.sh`. Guards bind this rollout to the prior release.

A page already open before deployment needs one reload to load the updated code
and connect to the new stream. Subsequent status changes require no page reload.

## Validation and rollback

- Frontend production build including TypeScript passed.
- Eleven frontend tests passed, including live row transitions, stale HTTP
  responses, summary changes without refetching and component compilation.
- A separate test of the exact patched production store passed with real Vue
  reactivity and Pinia, including preserved selection and object identity.
- Dashboard tests passed against an isolated disposable PostgreSQL database,
  including site scope, list permission, online/offline/overdue and null heartbeat.
- Linux amd64 service build passed. Service health, nginx configuration, public
  authentication rejection, public bundle hashes and cache headers verified.
- Browser loaded both deployed modules and exercised online/offline/overdue/online
  changes on a synthetic row, preserving the same reactive row without navigation.
  Browser session was logged out, so no authenticated customer dashboard or
  physical device transition was exercised in that browser check.
- Temporary PostgreSQL container stopped after validation. Automatic rollback
  timer stopped after successful production checks.

Backups and executable rollback: `/var/backups/qdt-live-status-20261106/rollback.sh`.
It restores both nginx configurations and disables the standalone service. The
previous UI release and main API binary are retained. No database migration or
customer-device configuration change was required.
