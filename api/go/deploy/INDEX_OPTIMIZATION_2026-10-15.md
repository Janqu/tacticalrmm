# Production index optimization, 2026-10-15

Target: tacticalrmm on rmm.q-dt.de, PostgreSQL 17.11, public.alerts_alert.
User authorized index optimization. No existing index or data was removed.

Applied `alerts-open-index.sql` outside a transaction:

- CREATE INDEX CONCURRENTLY qdt_alerts_open_time_id_idx on (alert_time,id)
  WHERE NOT hidden AND NOT resolved AND NOT snoozed.
- ANALYZE public.alerts_alert.
- Session lock timeout 5s, statement timeout 5min.

Before construction: four alert indexes (primary key, agent/check/task foreign
keys); no equivalent partial index, no transactions older than one minute,
27 GB available on the PostgreSQL filesystem. Creation and ANALYZE succeeded.
After construction: indisvalid=true, indisready=true, index size 64 kB.

## Measurements

Read-only EXPLAIN ANALYZE with buffers, before / after:

| Query | Before | After |
|---|---:|---:|
| Open visible unsnoozed IDs, ordered alert_time/id, LIMIT 10 | 30.136 ms | 0.140 ms |
| Count same predicate | 22.110 ms | 5.624 ms |

Top-N changed from sequential scan plus sort to index-only scan (10 heap fetches),
buffer hits 2369 -> 13. Count changed to bitmap index/heap scan.
Open-alert count changed from 1349 to 1347 between samples due to live activity.

Authenticated PATCH /alerts/ {"top":10}, source machine through SSH to loopback,
same API key, no response contents retained:

- Direct Go :18083 before: 1103.680, 1097.752, 1094.687 ms.
- Direct Go :18083 after: 66.848, 86.922, 56.850 ms.
- Nginx :8080 before: 1010.297, 1048.387, 879.775 ms.
- Nginx :8080 after: 63.377, 71.541, 45.456 ms.

Direct-Go sample median improved ~94%. Small sequential live samples, not p95/p99
or a public browser benchmark. No API binary, frontend or proxy was deployed.

## Deferred

The 34 MB SNMP device_id index overlaps the leading key of the device_id/metric/
timestamp index. Retained pending representative workload comparison. History
statistics/VACUUM and physical bloat inspection were not changed by this rollout.

Rollback if necessary: DROP INDEX CONCURRENTLY public.qdt_alerts_open_time_id_idx;
outside a transaction. It is an optional performance index, not a constraint.
