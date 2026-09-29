# Production management API trial — 2026-09-27

User authorized a short production API trial with rollback. Activation began at
13:23:54 UTC (15:23:54 Europe/Berlin). This is not a full Python retirement.

- Host: `rmm.q-dt.de`, public API: `api.q-dt.de`.
- Service: `rmm-go-trial`, binary: `/opt/rmm-go-trial/api`, loopback port 18083.
- Default management HTTP routes now proxy to Go. Agent `/api/v3/`, `/api/v4/`
  and `/qdt_snmp/probe/` routes remain on Django. Existing WebSockets, NATS,
  file/MCP proxy snippets and Python/Celery services remain in place.
- Go telemetry, NATS auth-file synchronization and delivery/dispatch workers are
  disabled. No Go recurring scheduler was installed. Frontend was not switched.
- Nine additive migrations (001, 002, 004–007, 009–011) committed atomically.
  Migration 008 was excluded: production lacks `agents_pushtoken`; push remains
  disabled. The initial failed migration attempt rolled back entirely.
- PostgreSQL custom dump validated with `pg_restore --list`, 419933042 bytes.
  Backup, original nginx files and root-only derived environment are under
  `/root/rmm-go-trial-20260927/` on the host. No secrets are stored in this log.
- Ten baseline/Go authenticated and anonymous route checks passed, then ten
  checks passed again through nginx. The temporary Knox token was deleted.
  Public HTTPS returned 200 with `X-QDT-API: go-trial`.

Automatic rollback was scheduled for **13:53:54 UTC / 15:53:54 Europe/Berlin**
using `rmm-go-trial-rollback.timer`. The trial was rolled back early after the
user reported an inactive-license banner; the timer was stopped. Django reports
`token_is_expired=False`. Go incorrectly sent the cookie domain `q-dt.de` to
the license checker instead of the configured API hostname `api.q-dt.de`.
The hostname correction now derives the verifier's `api` field from configured
`AGENT_API_URL`, never from a request header or cookie domain. Mock regression
and focused race tests passed. Production baseline and corrected Go both report
`token_is_expired=False`; all ten route comparisons pass again.

The corrected trial was reactivated at **13:30:42 UTC / 15:30:42 Europe/Berlin**.
Its automatic rollback is scheduled for **14:00:42 UTC / 16:00:42 Europe/Berlin**
using `rmm-go-trial-rollback-v2.timer`. The earlier `ROLLED_BACK` marker refers
to the first trial; `ACTIVATED_V2` records the corrected activation.

For immediate rollback, run `/root/rmm-go-trial-20260927/rollback` on the host.
It restores the original API nginx configuration, validates and reloads nginx,
then stops the trial service and records `ROLLED_BACK`. It does not restore the
database over ongoing production writes; the additive tables remain available.

The kill-switch watcher was disabled earlier at the user's explicit request.
It had interpreted a root SSH login as suspicious and blocked network traffic.
Fail2ban, CrowdSec and Wazuh remained active.
