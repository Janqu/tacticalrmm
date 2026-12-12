-- TestScheduledTaskClaims fixture: one linux agent without its own time zone
-- (core default UTC applies) and one daily task due at 10:15.
-- Runs with search_path set to the test schema.
DO $$ DECLARE r record; d text; BEGIN
FOR r IN SELECT table_name, column_name, data_type FROM information_schema.columns
 WHERE table_schema = current_schema()
 AND table_name IN ('agents_agent','autotasks_automatedtask','autotasks_taskresult','core_coresettings','clients_client','clients_site')
 AND is_nullable = 'NO' AND column_default IS NULL AND column_name <> 'id' LOOP
 d := CASE WHEN r.data_type = 'boolean' THEN 'false'
  WHEN r.data_type IN ('integer','smallint','bigint','numeric','double precision') THEN '0'
  WHEN r.data_type IN ('ARRAY','jsonb') THEN quote_literal('{}')
  WHEN r.data_type LIKE 'timestamp%' THEN 'now()' ELSE quote_literal('') END;
 EXECUTE format('ALTER TABLE %I ALTER COLUMN %I SET DEFAULT %s', r.table_name, r.column_name, d);
END LOOP; END $$;
INSERT INTO core_coresettings (default_time_zone) VALUES ('UTC');
INSERT INTO clients_client (id, name) VALUES (31, 'c');
INSERT INTO clients_site (id, name, client_id) VALUES (31, 's', 31);
INSERT INTO agents_agent (id, agent_id, hostname, site_id, plat, monitoring_type, time_zone)
 VALUES (31, 'posix-schedule-contract-agent', 'h', 31, 'linux', 'server', NULL);
INSERT INTO autotasks_automatedtask (id, agent_id, name, task_type, run_time_date, enabled, win_task_name)
 VALUES (31, 31, 't', 'daily', '2026-01-01 10:15:00+00', true, 't31');
INSERT INTO autotasks_taskresult (id, agent_id, task_id, run_status) VALUES (31, 31, 31, '');
