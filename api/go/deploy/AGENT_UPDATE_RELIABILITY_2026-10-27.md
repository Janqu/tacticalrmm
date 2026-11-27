# Agent update delivery repair — 2026-10-27

The scheduled jobs were configured for qdt6 while the API published qdt15. Old pending update rows prevented retries, delivery only confirmed the broker flush, and reconciliation did not use each action's target version. One unreachable recipient could stop a manual batch.

Manual and automatic updates now share a claim under the agent row lock. A pending action can be retried after 30 minutes, using the same row and the current validated release. Delivery requires an agent response (`ok`, `updaterunning`, or `already-current`). A delivery timeout leaves a durable pending action and does not stop other recipients. Manual responses include `deferred`; acceptance does not mean installation succeeded.

Reconciliation compares the action's exact target with the reported version and requires a check-in after dispatch. Explicitly targeted updates can complete even when the device subsequently goes offline. Agent-first locking avoids conflicting claim/reconciliation lock order; `SKIP LOCKED` defers busy agents to the next pass without failing the whole reconciliation.

## Production deployment

The scoped API service `rmm-go-installer` now also receives exact nginx routes `/agents/update/` and `/agents/versions/`. Its existing five installer routes and disabled background workers remain in place. The primary API and frontend were not redeployed.

API binary `/opt/rmm-go-trial/installer-api`: SHA-256 `683a428f4c4679f97b9a92ab54450bfc03d052390763b660a6a23d41177731cf`.

Superseded later the same evening by the compatibility repair described in [the follow-up report](AGENT_UPDATE_FOLLOWUP_2026-10-27.md), including current binary hashes and the additional remote preflight route.

Scheduled binary `/opt/rmm-go-trial/agent-update-jobs`: SHA-256 `78882dcf93cdefc38d2bf96c19537f0537515071cedd7fcb10d896bda8a90796` (final `jobs-skip-locked` artifact; the staging manifest also retains the initial pre-lock-contention build).

Only `qdt-rmm-scheduled@resolve-pending-actions.service` and `qdt-rmm-scheduled@agent-auto-update.service` have `90-agent-update.conf` overrides. These select the repaired binary and load `/etc/rmm-go-trial-agent-release.env` after the existing jobs environment so both use the API's published release. Other scheduled jobs are unchanged. Future deployments must preserve or explicitly replace these overrides and all seven scoped API routes.

Artifacts: `/var/tmp/qdt-agent-update-repair-20261027`. Backup and rollback: `/var/backups/qdt-agent-update-repair-20261027/rollback.sh`. Rollback restores the previous API, nginx configuration and job commands; automatic updates remain paused for review. Correctly reconciled statuses are retained. A private CSV backup of preceding update actions is retained on the host.

## Validation

Race-enabled tests cover accepted/rejected responses, durable ambiguous delivery, batch continuation, stale action reuse, retry cooldown, automatic retargeting and PostgreSQL reconciliation. `go vet` passed for the API, jobs and scheduled command packages. Agentbus tests passed separately.

Production dry runs selected 560 pending actions, of which 265 were already installed and eligible for reconciliation. The first repaired resolver completed those 265. Public checks verified authenticated update routes, an empty batch, unauthenticated rejection, preserved multi-device installer capabilities and OAuth metadata.

Windows pilot: Jung-CAD-PC02, action 2354607, reused its old qdt11 pending row to deliver qdt15 from qdt10. The agent acknowledged receipt; its installation log confirms successful file replacement, service restart and no Windows reboot requirement. A fresh qdt15 check-in and completed original action were verified. Both pre-existing timers are active again; the safety rollback timer was stopped. Verification is recorded in the production backup's `VERIFIED` marker.

Offline devices can only receive an update when reachable on a later automatic cycle. Linux/macOS installation was not exercised by this Windows pilot. No new agent or bootstrap release was built.

The next regular automatic cycle at 21:35 UTC completed successfully in 20 seconds: 123 due, 122 acknowledged, one unconfirmed, zero definite failures and 487 skipped. Within the first minute, 76 agents had already reported qdt15 after dispatch. The unconfirmed action remains pending for retry; acceptance and successful installation remain separate counts.
