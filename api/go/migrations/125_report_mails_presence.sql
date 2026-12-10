-- Report deliveries: several send times, weekday filter for daily schedules
-- (0 = Monday, empty = every day) and an optional HTML attachment.
-- run_times '[]' means "use run_time" (rows saved before this migration).
ALTER TABLE qdt_reports_reportdelivery
 ADD COLUMN IF NOT EXISTS run_times jsonb NOT NULL DEFAULT '[]'::jsonb,
 ADD COLUMN IF NOT EXISTS weekdays jsonb NOT NULL DEFAULT '[]'::jsonb,
 ADD COLUMN IF NOT EXISTS attach_html boolean NOT NULL DEFAULT false;

-- Online/offline transitions per agent for the "power" report. Kept 90 days
-- (scheduled job prune-presence-events).
CREATE TABLE IF NOT EXISTS qdt_agent_presence_event (
 id bigserial PRIMARY KEY,
 agent_id integer NOT NULL REFERENCES agents_agent(id) ON DELETE CASCADE,
 online boolean NOT NULL,
 at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS qdt_agent_presence_event_agent_at ON qdt_agent_presence_event(agent_id, at);

-- last_seen has several writers (Go telemetry, nats-api, agent startup), so the
-- transition is detected here. The WHEN clause keeps ordinary check-ins free:
-- the function runs only when the previous check-in is older than the agent's
-- offline_time (the same rule as the API's online/offline status). It then
-- records the switch-off at the last check-in before the gap and the switch-on
-- now. SECURITY DEFINER: a writer without rights on the event table must
-- never lose its check-in.
CREATE OR REPLACE FUNCTION qdt_agent_presence_capture() RETURNS trigger
 LANGUAGE plpgsql SECURITY DEFINER SET search_path FROM CURRENT AS $$
BEGIN
 IF OLD.last_seen IS NOT NULL THEN
  INSERT INTO qdt_agent_presence_event(agent_id, online, at) VALUES (NEW.id, false, OLD.last_seen);
 END IF;
 INSERT INTO qdt_agent_presence_event(agent_id, online, at) VALUES (NEW.id, true, NEW.last_seen);
 RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS qdt_agent_presence_capture ON agents_agent;
CREATE TRIGGER qdt_agent_presence_capture AFTER UPDATE OF last_seen ON agents_agent
 FOR EACH ROW WHEN (NEW.last_seen IS NOT NULL AND OLD.offline_time > 0
  AND (OLD.last_seen IS NULL OR NEW.last_seen - OLD.last_seen > make_interval(mins => OLD.offline_time)))
 EXECUTE FUNCTION qdt_agent_presence_capture();

-- Production: tables belong to postgres, the API runs as cetvwjar (see 124).
DO $$
BEGIN
 IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='cetvwjar') THEN
  GRANT SELECT, INSERT, DELETE ON qdt_agent_presence_event TO cetvwjar;
  GRANT USAGE, SELECT ON SEQUENCE qdt_agent_presence_event_id_seq TO cetvwjar;
 END IF;
END $$;
