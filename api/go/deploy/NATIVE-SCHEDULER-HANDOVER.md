# Native scheduler handover

Production closure on 2026-10-28: see [verified retirement](PYTHON_RETIREMENT_2026-10-28.md).
The native inventory digest now runs at 06:30 UTC daily. Python units are masked;
their ActiveState remains inactive, so the existing ownership guards still apply.

Callers: ops runbook; links from PYTHON_REMAINDER / GO_SCHEDULER_PREPARATION.
No prior file under api/go/deploy (only output/qdt-rmm-go/deploy copy).
No database schemas; documents systemd units and dry-run order only.
User instruction: "weiter gehts"

Updated for the current `api/go` job list (2026-10-12). Units are prepared only;
nothing is enabled here. Production activation still requires SSH and a drained
Celery broker.

## What this tree provides

| Artifact | Role |
| --- | --- |
| `native-schedules.sh --render` | Print two services and sixteen timers |
| `native-schedules.sh --install` | Install units after `systemd-analyze verify`; **does not enable timers** |
| `jobs.env.example` | Template for `/etc/qdt-rmm/jobs.env` (mode 0600) |
| `cmd/scheduled-jobs` | One-shot Go jobs invoked by the template service |

`legacy-reports` is optional. If `/opt/rmm-go-trial/legacy-reports` is missing,
`--install` skips that service and timer. Render always shows the full set.

Celery ownership guards: each oneshot refuses to start unless both
`celery.service` and `celerybeat.service` report `ActiveState=inactive`.

## Schedule map (UTC)

| Timer / job | Cadence | Notes |
| --- | --- | --- |
| `send-due-reports` | every minute | QDT reports |
| `auto-approve-win-updates` | 00/08/16:02 | |
| `install-scheduled-win-updates` | *:05 | |
| `agent-auto-update` | *:35 | needs manifest + `LATEST_AGENT_VER` |
| `remove-orphaned-tasks` | */2 at :50 | Windows `TacticalRMM_*` name sweep |
| `agent-availability` | every 150s | outage/recovery sweep |
| `unsnooze-alerts` | *:10 | |
| `core-maintenance` | *:15 | includes configured prune/fault cleanup |
| `refresh-client-site-checks` | every 3 min | replaces Python `cache_db_fields_task` DB badges (live summaries; no pickle cache) |
| `sync-posix-tasks` / `sync-windows-tasks` | every 2 min | |
| `prune-snmp-readings` | 03:17 daily | |
| `resolve-pending-actions` | every 100s | agent-update pending rows |
| `run-scheduled-tasks` | every minute | POSIX runner |
| `resolve-alerts` | every 80s | |
| `legacy-reports` | every minute | only if binary present |

Existing Mesh, Matrix outbox, policy-sync and backup timers must keep a single owner.

Not scheduled here (run manually or via Compose `jobs` profile when needed):
`prune-backup-retention`, `run-backup-profiles`,
standalone `prune-agent-history` / `prune-resolved-alerts` (covered by
`core-maintenance` when retention days are configured).

## Activation order

1. Rollback directory: service files, enablement, binaries, nginx, env; validated DB backup.
2. Install current `scheduled-jobs` (and optional `legacy-reports`) under `/opt/rmm-go-trial/`.
3. Copy effective API env to `/etc/qdt-rmm/jobs.env` (0600). Do not print secrets.
4. Dry-run each job as `tactical` with that EnvironmentFile. Review counts; for
   legacy PDFs preview every enabled schedule to a private path.
5. Confirm nginx has no Python upstream; drain ambiguous Matrix/SMTP rows manually.
6. Stop `celerybeat`, wait until Celery inspect shows empty active/reserved/scheduled
   **and** broker queues/unacked are clear (empty inspect alone is not enough).
7. Stop and disable `celery`, `celerybeat`, `rmm`, `daphne`.
8. `sh native-schedules.sh --install` then enable the sixteen (or fourteen without
   legacy) `qdt-rmm-native-*.timer` units explicitly.
9. Verify API/UI, agent check-ins, callbacks, policy sync and timer exit codes.
   Keep the Python install for rollback.

Rollback: stop new timers, wait for in-flight oneshots, restore previous
units/binary/env and their enabled states. Review uncertain external
sends/commands before re-enabling any producer.

## Local checks

```sh
cd api/go
go test ./deploy -count=1
sh deploy/native-schedules.sh --render | head
```
