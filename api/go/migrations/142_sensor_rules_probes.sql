-- Sensor rules (pause windows, delayed notifications per recipient), network
-- probes executed by agents, and per-sensor interval/enable overrides.

-- Pause: half-hour slots of the week in the core default time zone,
-- 0 = Monday 00:00-00:30 ... 335 = Sunday 23:30-24:00.
ALTER TABLE qdt_sensor_threshold ADD COLUMN IF NOT EXISTS pause_slots jsonb NOT NULL DEFAULT '[]'
  CHECK (jsonb_typeof(pause_slots) = 'array' AND jsonb_array_length(pause_slots) <= 336);

-- Who is told, how, and after how many minutes the alert must still be open.
CREATE TABLE IF NOT EXISTS qdt_sensor_notify (
  id bigserial PRIMARY KEY,
  threshold_id bigint NOT NULL REFERENCES qdt_sensor_threshold(id) ON DELETE CASCADE,
  target_type text NOT NULL CHECK (target_type IN ('user','role')),
  target_id bigint NOT NULL,
  channel text NOT NULL CHECK (channel IN ('email','push','ticket','digest')),
  delay_minutes integer NOT NULL DEFAULT 0 CHECK (delay_minutes BETWEEN 0 AND 10080),
  UNIQUE (threshold_id, target_type, target_id, channel, delay_minutes)
);

-- Which rule an open sensor alert belongs to; paused problems wait here
-- without an alert until their pause ends.
ALTER TABLE qdt_sensor_latest ADD COLUMN IF NOT EXISTS threshold_id bigint REFERENCES qdt_sensor_threshold(id) ON DELETE SET NULL;
ALTER TABLE qdt_sensor_latest ADD COLUMN IF NOT EXISTS deferred boolean NOT NULL DEFAULT false;
CREATE INDEX IF NOT EXISTS qdt_sensor_latest_deferred ON qdt_sensor_latest(agent_id) WHERE deferred;

-- One notification per alert, recipient and channel. user_id 0 is the ticket.
-- resolved_* is set only for recipients that got the problem notice.
CREATE TABLE IF NOT EXISTS qdt_sensor_notification (
  alert_id integer NOT NULL REFERENCES alerts_alert(id) ON DELETE CASCADE,
  channel text NOT NULL CHECK (channel IN ('email','push','ticket','digest')),
  user_id bigint NOT NULL,
  notify_id bigint REFERENCES qdt_sensor_notify(id) ON DELETE SET NULL,
  state text NOT NULL DEFAULT 'sending' CHECK (state IN ('sending','sent','failed','queued')),
  sent_at timestamptz NOT NULL DEFAULT now(),
  resolved_state text CHECK (resolved_state IN ('sending','sent','failed','queued','skipped')),
  resolved_at timestamptz,
  PRIMARY KEY (alert_id, channel, user_id)
);
-- Escalation steps already handled for an alert (a role may expand to users
-- that an earlier step already notified).
CREATE TABLE IF NOT EXISTS qdt_sensor_escalation (
  alert_id integer NOT NULL REFERENCES alerts_alert(id) ON DELETE CASCADE,
  notify_id bigint NOT NULL REFERENCES qdt_sensor_notify(id) ON DELETE CASCADE,
  at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (alert_id, notify_id)
);
CREATE INDEX IF NOT EXISTS qdt_sensor_notification_digest ON qdt_sensor_notification(user_id) WHERE channel='digest' AND state='queued';

CREATE TABLE IF NOT EXISTS qdt_sensor_probe (
  id bigserial PRIMARY KEY,
  site_id bigint REFERENCES clients_site(id) ON DELETE CASCADE,
  agent_id integer REFERENCES agents_agent(id) ON DELETE CASCADE,
  name text NOT NULL DEFAULT '',
  type text NOT NULL CHECK (type IN ('ping','tcp','http','smtp','imap','pop3','dns')),
  target text NOT NULL CHECK (length(target) BETWEEN 1 AND 253),
  port integer CHECK (port BETWEEN 1 AND 65535),
  interval_s integer NOT NULL DEFAULT 300 CHECK (interval_s BETWEEN 60 AND 86400),
  expect jsonb NOT NULL DEFAULT '{}',
  enabled boolean NOT NULL DEFAULT true,
  updated_at timestamptz NOT NULL DEFAULT now(),
  CHECK ((site_id IS NULL) <> (agent_id IS NULL))
);
CREATE INDEX IF NOT EXISTS qdt_sensor_probe_agent ON qdt_sensor_probe(agent_id) WHERE agent_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS qdt_sensor_probe_site ON qdt_sensor_probe(site_id) WHERE site_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS qdt_sensor_override (
  id bigserial PRIMARY KEY,
  scope text NOT NULL CHECK (scope IN ('global','client','site','agent')),
  scope_id bigint,
  sensor text NOT NULL CHECK (sensor ~ '^[a-z][a-z0-9_]{1,39}$'),
  interval_s integer CHECK (interval_s BETWEEN 60 AND 86400),
  enabled boolean,
  updated_at timestamptz NOT NULL DEFAULT now(),
  CHECK ((scope = 'global') = (scope_id IS NULL)),
  CHECK (interval_s IS NOT NULL OR enabled IS NOT NULL)
);
CREATE UNIQUE INDEX IF NOT EXISTS qdt_sensor_override_unique ON qdt_sensor_override(scope, COALESCE(scope_id, 0), sensor);
