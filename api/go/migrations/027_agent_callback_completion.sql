-- Replay-safe completion boundaries for agent callbacks (idempotent).

-- Post-update reboot: at most one rebootnow per agent boot session. A claim is
-- committed before publication; only a definitely-unsent ('failed') claim or a
-- changed agents_agent.boot_time allows another reboot request.
CREATE TABLE IF NOT EXISTS qdt_winupdate_reboot (
 agent_id integer PRIMARY KEY REFERENCES agents_agent(id) ON DELETE CASCADE,
 boot_time double precision,
 generation bigint NOT NULL DEFAULT 1,
 state text NOT NULL CHECK (state IN ('claimed','published','uncertain','failed')),
 claimed_at timestamptz NOT NULL DEFAULT now(),
 finished_at timestamptz,
 last_error text NOT NULL DEFAULT ''
);

-- Script output emailed after its history callback. SMTP has no idempotency
-- key: a committed 'sending' claim is never retried automatically.
-- expires_at is the result deadline while awaiting_result, then the delivery
-- deadline while pending (no backlog replay).
CREATE TABLE IF NOT EXISTS qdt_script_email_delivery (
 history_id bigint PRIMARY KEY REFERENCES agents_agenthistory(id) ON DELETE CASCADE,
 subject text NOT NULL,
 recipients jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(recipients)='array'),
 body text,
 state text NOT NULL DEFAULT 'awaiting_result' CHECK (state IN ('awaiting_result','pending','sending','sent','failed','timed_out','cancelled')),
 created_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz NOT NULL,
 attempted_at timestamptz,
 completed_at timestamptz,
 last_error text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS qdt_script_email_delivery_open ON qdt_script_email_delivery(expires_at) WHERE state IN ('awaiting_result','pending');
