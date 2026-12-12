-- Dashboard alert count and top-N (PATCH /alerts/ with "top") filter open alerts and
-- order by (alert_time, id). Production 2026-10-15: ~96,500 alerts, ~1,300 open, no index
-- beyond PK/FKs, so every dashboard load scanned the whole table.
-- Plain CREATE INDEX (not CONCURRENTLY): migrations run in one transaction; the table
-- is small enough that the brief write lock is acceptable.
CREATE INDEX IF NOT EXISTS go_alerts_alert_open_idx
    ON alerts_alert (alert_time, id)
    WHERE NOT hidden AND NOT resolved AND NOT snoozed;
