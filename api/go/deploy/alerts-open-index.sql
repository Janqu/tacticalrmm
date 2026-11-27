-- Operational migration: execute with psql -v ON_ERROR_STOP=1, NOT inside a transaction.
-- Check pg_indexes first; a same-named invalid/different index must be reviewed.
SET lock_timeout = '5s';
SET statement_timeout = '5min';
CREATE INDEX CONCURRENTLY qdt_alerts_open_time_id_idx
ON public.alerts_alert (alert_time, id)
WHERE NOT hidden AND NOT resolved AND NOT snoozed;
ANALYZE public.alerts_alert;
-- Rollback, only if required: DROP INDEX CONCURRENTLY public.qdt_alerts_open_time_id_idx;
