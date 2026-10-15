# Agent collection routes — production hotfix

`GET /agents/versions/` and `GET /agents/scripthistory/` were registered after
`GET /agents/:agent_id/`. The generic handler interpreted the literal segment as
an agent ID and returned 404 after authentication. Anonymous 401 checks alone
did not reveal this routing error.

Moved both literal routes before agent reads in the deployed backup-release
source and `output/qdt-rmm-go`. The main `api/go` already used the correct order.
Added `TestAgentLiteralRoutesAreNotDeviceIDs` to all three source trees. It drives
the actual application router with handler markers: both endpoints failed before
the fix and all cases pass afterward, including ordinary agent details.

Deployed only the API binary. Rollback and prior binary:
`/root/qdt-agent-routes-20261003/rollback` and `api.before`.
Automatic rollback timer stopped after verification. No database, frontend,
backup schedules or agent update settings changed; no device updates started.

Verified 11 authenticated HTTP 200 responses and 11 anonymous HTTP 401 responses,
including versions, script history (limit 1), Backup and MDM. Versions response
contains one configured version and 602 agents. Live public browser dialog
“Agents aktualisieren” displays `2.11.1-qdt6` and `0 von 602 ausgewählt`.
Release artifacts and exact hotfix source change are under
`ignore/agent-routes-20261003/` and
`ignore/backup-production-20261003/api/internal/httpapi/server.go`.
