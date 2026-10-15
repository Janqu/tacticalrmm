
CREATE TABLE IF NOT EXISTS qdt_alert_action_queue (
 alert_id integer NOT NULL REFERENCES alerts_alert(id) ON DELETE CASCADE,
 recovery boolean NOT NULL,
 state text NOT NULL DEFAULT 'pending' CHECK(state IN ('pending','claimed','completed','cancelled','uncertain','failed')),
 created_at timestamptz NOT NULL DEFAULT now(),
 claimed_at timestamptz,
 completed_at timestamptz,
 last_error text NOT NULL DEFAULT '',
 PRIMARY KEY(alert_id,recovery)
);
CREATE INDEX IF NOT EXISTS qdt_alert_action_pending ON qdt_alert_action_queue(created_at) WHERE state='pending';

