-- Safe agent-reported metadata only; no result payloads or credentials.
CREATE TABLE IF NOT EXISTS go_remediation_outbox_status (
 agent_id bigint NOT NULL REFERENCES agents_agent(id) ON DELETE CASCADE,
 dispatch_id bigint NOT NULL CHECK(dispatch_id>0),
 revision bigint NOT NULL CHECK(revision>=0),
 summary jsonb NOT NULL,
 truncated boolean NOT NULL DEFAULT false,
 seen_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(agent_id,dispatch_id)
);
CREATE INDEX IF NOT EXISTS go_remediation_outbox_status_seen ON go_remediation_outbox_status(seen_at DESC);
