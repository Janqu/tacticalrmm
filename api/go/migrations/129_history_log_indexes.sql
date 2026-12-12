-- Indexes for the fastest-growing tables, which had none beyond PK/FKs:
--   check history graph: WHERE check_id AND agent_id [AND x range] ORDER BY x DESC
--   audit log list:      time filter, count and ORDER BY entry_time
--   core-maintenance:    hourly prune by x / entry_time / time
-- On a large production database create them first without blocking writes
-- (one statement at a time, outside a transaction); this file is then a no-op:
--   CREATE INDEX CONCURRENTLY IF NOT EXISTS go_checkhistory_check_agent_x_idx ON checks_checkhistory (check_id, agent_id, x);
--   CREATE INDEX CONCURRENTLY IF NOT EXISTS go_checkhistory_x_idx ON checks_checkhistory (x);
--   CREATE INDEX CONCURRENTLY IF NOT EXISTS go_auditlog_entry_time_idx ON logs_auditlog (entry_time);
--   CREATE INDEX CONCURRENTLY IF NOT EXISTS go_debuglog_entry_time_idx ON logs_debuglog (entry_time);
--   CREATE INDEX CONCURRENTLY IF NOT EXISTS go_agenthistory_time_idx ON agents_agenthistory (time);
CREATE INDEX IF NOT EXISTS go_checkhistory_check_agent_x_idx ON checks_checkhistory (check_id, agent_id, x);
CREATE INDEX IF NOT EXISTS go_checkhistory_x_idx ON checks_checkhistory (x);
CREATE INDEX IF NOT EXISTS go_auditlog_entry_time_idx ON logs_auditlog (entry_time);
CREATE INDEX IF NOT EXISTS go_debuglog_entry_time_idx ON logs_debuglog (entry_time);
CREATE INDEX IF NOT EXISTS go_agenthistory_time_idx ON agents_agenthistory (time);
