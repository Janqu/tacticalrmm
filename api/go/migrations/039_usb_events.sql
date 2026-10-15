-- USB connect/remove/block history reported by the agent monitor.
CREATE TABLE IF NOT EXISTS go_usb_event (
 id bigserial PRIMARY KEY,
 agent_id bigint NOT NULL REFERENCES agents_agent(id) ON DELETE CASCADE,
 action text NOT NULL CHECK(action IN ('connected','removed','blocked')),
 instance_id text NOT NULL,
 name text NOT NULL DEFAULT '',
 vendor_id text NOT NULL DEFAULT '',
 product_id text NOT NULL DEFAULT '',
 serial text NOT NULL DEFAULT '',
 port_key text NOT NULL DEFAULT '',
 class text NOT NULL DEFAULT '',
 manufacturer text NOT NULL DEFAULT '',
 storage boolean NOT NULL DEFAULT false,
 allowed boolean NOT NULL DEFAULT true,
 error_msg text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS go_usb_event_agent_time ON go_usb_event (agent_id, created_at DESC);
