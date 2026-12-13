-- Standardized agent sensors: latest state per reading, hourly aggregates,
-- confirmed state changes, and server-side thresholds. Agents push readings
-- with the "agent-sensors" telemetry; the API evaluates and debounces them.

CREATE TABLE IF NOT EXISTS qdt_sensor_latest (
  agent_id integer NOT NULL REFERENCES agents_agent(id) ON DELETE CASCADE,
  sensor text NOT NULL,
  subject text NOT NULL DEFAULT '',
  metric text NOT NULL,
  value double precision,
  text text NOT NULL DEFAULT '',
  unit text NOT NULL DEFAULT '',
  state text NOT NULL CHECK (state IN ('ok','warning','critical','unknown')),
  agent_state text NOT NULL CHECK (agent_state IN ('ok','warning','critical','unknown')),
  pending_state text CHECK (pending_state IN ('ok','warning','critical','unknown')),
  pending_count integer NOT NULL DEFAULT 0,
  message text NOT NULL DEFAULT '',
  attrs jsonb NOT NULL DEFAULT '{}',
  updated_at timestamptz NOT NULL DEFAULT now(),
  state_since timestamptz NOT NULL DEFAULT now(),
  alert_id integer REFERENCES alerts_alert(id) ON DELETE SET NULL,
  PRIMARY KEY (agent_id, sensor, subject, metric)
);
CREATE INDEX IF NOT EXISTS qdt_sensor_latest_problem ON qdt_sensor_latest(sensor, state) WHERE state <> 'ok';
CREATE INDEX IF NOT EXISTS qdt_sensor_latest_updated ON qdt_sensor_latest(updated_at);

-- Retention 90 days (prune-sensor-data).
CREATE TABLE IF NOT EXISTS qdt_sensor_hourly (
  agent_id integer NOT NULL REFERENCES agents_agent(id) ON DELETE CASCADE,
  sensor text NOT NULL,
  subject text NOT NULL DEFAULT '',
  metric text NOT NULL,
  hour timestamptz NOT NULL,
  min double precision NOT NULL,
  max double precision NOT NULL,
  avg double precision NOT NULL,
  samples integer NOT NULL,
  PRIMARY KEY (agent_id, sensor, subject, metric, hour)
);
CREATE INDEX IF NOT EXISTS qdt_sensor_hourly_hour ON qdt_sensor_hourly(hour);

-- State changes only; retention 180 days. dispatched: alerts and flow
-- triggers were handled by the sensor-events worker.
CREATE TABLE IF NOT EXISTS qdt_sensor_event (
  id bigserial PRIMARY KEY,
  agent_id integer NOT NULL REFERENCES agents_agent(id) ON DELETE CASCADE,
  sensor text NOT NULL,
  subject text NOT NULL DEFAULT '',
  metric text NOT NULL,
  from_state text NOT NULL,
  to_state text NOT NULL,
  value double precision,
  text text NOT NULL DEFAULT '',
  message text NOT NULL DEFAULT '',
  at timestamptz NOT NULL DEFAULT now(),
  dispatched boolean NOT NULL DEFAULT false
);
CREATE INDEX IF NOT EXISTS qdt_sensor_event_agent ON qdt_sensor_event(agent_id, at DESC);
CREATE INDEX IF NOT EXISTS qdt_sensor_event_at ON qdt_sensor_event(at);
CREATE INDEX IF NOT EXISTS qdt_sensor_event_pending ON qdt_sensor_event(id) WHERE NOT dispatched;

CREATE TABLE IF NOT EXISTS qdt_sensor_threshold (
  id bigserial PRIMARY KEY,
  scope text NOT NULL CHECK (scope IN ('global','client','site','agent')),
  scope_id bigint,
  sensor text NOT NULL CHECK (sensor ~ '^[a-z][a-z0-9_]{1,39}$'),
  metric text NOT NULL CHECK (metric ~ '^[a-z][a-z0-9_]{0,39}$'),
  subject_pattern text NOT NULL DEFAULT '*' CHECK (length(subject_pattern) BETWEEN 1 AND 200),
  warning double precision,
  critical double precision,
  direction text NOT NULL DEFAULT 'above' CHECK (direction IN ('above','below')),
  consecutive integer NOT NULL DEFAULT 2 CHECK (consecutive BETWEEN 1 AND 20),
  enabled boolean NOT NULL DEFAULT true,
  updated_at timestamptz NOT NULL DEFAULT now(),
  CHECK ((scope = 'global') = (scope_id IS NULL)),
  CHECK (warning IS NOT NULL OR critical IS NOT NULL)
);
CREATE UNIQUE INDEX IF NOT EXISTS qdt_sensor_threshold_unique
  ON qdt_sensor_threshold(scope, COALESCE(scope_id, 0), sensor, metric, subject_pattern);

INSERT INTO qdt_sensor_threshold(scope, sensor, metric, warning, critical, direction, consecutive) VALUES
  ('global', 'disk_usage', 'used_percent', 85, 95, 'above', 2),
  ('global', 'memory', 'used_percent', 90, 97, 'above', 2),
  ('global', 'cpu', 'usage_percent', 90, 98, 'above', 3),
  ('global', 'disk_health', 'wearout_percent', 20, 10, 'below', 2),
  ('global', 'temperature', 'temperature_c', 80, 90, 'above', 2)
ON CONFLICT DO NOTHING;

-- Flow runs started by a sensor state change.
ALTER TABLE go_automation_flow_run DROP CONSTRAINT IF EXISTS go_automation_flow_run_trigger_check;
ALTER TABLE go_automation_flow_run ADD CONSTRAINT go_automation_flow_run_trigger_check
  CHECK (trigger IN ('manual','schedule','alarm','webhook','sensor'));
