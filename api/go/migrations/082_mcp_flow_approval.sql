CREATE TABLE IF NOT EXISTS go_mcp_flow_approval (
 id bigserial PRIMARY KEY,
 flow_id bigint NOT NULL,
 version integer NOT NULL,
 owner_id bigint NOT NULL,
 grant_id text NOT NULL,
 agent_id text NOT NULL,
 due_at timestamptz NOT NULL,
 expires_at timestamptz NOT NULL,
 decision text CHECK (decision IN ('approved','denied')),
 decided_at timestamptz,
 run_id bigint REFERENCES go_automation_flow_run(id),
 FOREIGN KEY (flow_id,version) REFERENCES go_automation_flow_version(flow_id,version),
 UNIQUE (flow_id,version,agent_id,owner_id,grant_id,due_at)
);
CREATE INDEX IF NOT EXISTS go_mcp_flow_approval_owner_due ON go_mcp_flow_approval(owner_id,due_at DESC,id DESC);
