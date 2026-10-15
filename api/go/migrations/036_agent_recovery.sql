CREATE TABLE IF NOT EXISTS qdt_agent_recovery_queue (
 id bigserial PRIMARY KEY,
 agent_id bigint NOT NULL REFERENCES agents_agent(id) ON DELETE CASCADE,
 mode text NOT NULL CHECK (mode IN ('mesh','tacagent')),
 state text NOT NULL DEFAULT 'pending' CHECK(state IN ('pending','sending','sent','failed','expired')),
 created_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz NOT NULL DEFAULT now()+interval '10 minutes',
 attempted_at timestamptz,
 completed_at timestamptz,
 last_error text NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS qdt_agent_recovery_active ON qdt_agent_recovery_queue(agent_id,mode) WHERE state IN ('pending','sending');
