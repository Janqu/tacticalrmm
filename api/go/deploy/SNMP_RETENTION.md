# SNMP storage rollout

Schema deployed in production on 2026-10-29. Retention job activation is a separate rollout; the repair below did not run pruning.

- `go_snmp_latest`: last sample per device/metric, maintained by an INSERT trigger for both Go and Python ingestion. Offline devices keep their last sample; deleting a device cascades to the new tables.
- Raw data: seven days, rounded down to the UTC hour (at most one extra hour).
- Hourly data: 90 days, with numeric sample count, sum, minimum, maximum and last value/text. History returns the last value plus optional average/minimum/maximum and `resolution=hour`; raw rows have `resolution=raw`. Counter values are not replaced by averages.
- `pages.total`: UTC monthly last value and sticky reset flag, retaining twelve months plus the preceding baseline month. Existing monthly response shape is preserved. Older requests can return less history; expired samples cannot be reconstructed.

## Deployment gate

1. Back up the database and test restore. Disable the old Python SNMP pruning schedule and pause the Go `prune-snmp-readings` timer during rollout.
2. Test migration 041 on a production-sized staging copy. Apply it **in a transaction** with a lock timeout and maintenance window: latest-value backfill scans existing history and temporarily blocks inserts. It deletes no history.
3. Deploy the updated API and scheduled-jobs binary together. Run `--job prune-snmp-readings --dry-run` and review eligible raw rows. Compare latest/history and printer monthly results before pruning.
4. Run the job once under observation, then enable the existing daily 03:17 schedule. Aggregation and deletion are atomic, with a 2-second lock acquisition timeout and 30-second job timeout. A first run on a large backlog may time out; do not raise production timeouts blindly. Validate the initial backfill in staging first.
5. Verify repeated runs do not double-count, offline-device latest values survive, and device/site authorization remains effective. No second scheduler is installed by this change.

Rollback before first prune: restore previous binaries; extra tables are harmless. After pruning, a binary rollback alone cannot restore raw history; restore the backup or keep the summary-aware readers. Do not drop the summary tables after pruning.

Integration check: `TRMM_REPORT_TEST_POSTGRES=1 go test ./internal/httpapi -run TestSNMPRetentionPostgres` against the repository's disposable local test database, never production.


## Production schema repair — 2026-10-29

The active readers already joined `go_snmp_latest` and unioned `go_snmp_hourly`, but migration 041 had not been applied. PostgreSQL reported missing relations, causing HTTP 500 on `/qdt_snmp/latest/` and `/qdt_snmp/devices/106/readings/?days=7`.

Applied migration 041's schema as the existing table owner, with a 3-second lock acquisition limit and 20-second statement limit. The original migration was preserved; its initial latest-value INSERT was separated and backfilled across 121 devices in individual transactions with a 2-second lock limit and 30-second statement limit. The INSERT trigger was active before backfill, and `ON CONFLICT DO NOTHING` preserves newer incoming samples. Existing dbreader read access was preserved. No raw rows were updated/deleted, no retention function was invoked and no scheduler or binary was changed.

Artifacts: `/var/tmp/qdt-snmp-history-repair-20261029` (`041-original.sql`, `041-schema.sql`, `041-backfill-device.sql`, `deploy.py`). Backup and SQL verification: `/var/backups/qdt-snmp-history-repair-20261029`; `snmp.pgdump` contains both existing SNMP device and reading tables. Repair orchestration is retained locally as `repair-snmp-history-schema-20261029.py` and refuses to run if any of the new tables already exists.

Verified: PostgreSQL migration/retention/history tests passed locally. All 121 device backfills completed. The API owner's seven-day union query for device 106 returns 4,032 readings, and its latest values match source rows. An authenticated browser renders 2,016 points for `supply.black` over seven days. Nginx recorded the exact reported GET returning HTTP 200 at 2026-10-29 21:39:39 UTC. No API or frontend redeployment was required.

Recovery before pruning: retain the additive schema and source data, and repair forward. The backup is available if restoration becomes necessary. Do not drop the new tables while the active readers use them. Complete the existing retention deployment gate separately before changing the pruning job.
