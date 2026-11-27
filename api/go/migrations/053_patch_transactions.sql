CREATE TABLE IF NOT EXISTS qdt_patch_run (
    id varchar(32) PRIMARY KEY,
    agent_id bigint NOT NULL REFERENCES agents_agent(id) ON DELETE CASCADE,
    state varchar(20) NOT NULL CHECK (state IN ('previewed','dispatching','running','succeeded','failed','drifted','uncertain')),
    fingerprint varchar(64) NOT NULL,
    plan jsonb NOT NULL,
    report jsonb NOT NULL,
    agent_sequence bigint NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    approved_at timestamptz,
    approved_by text NOT NULL DEFAULT '',
    license_accepted boolean NOT NULL DEFAULT false,
    contact_error text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS qdt_patch_run_agent_history ON qdt_patch_run(agent_id, created_at DESC);
CREATE UNIQUE INDEX IF NOT EXISTS qdt_patch_run_one_active ON qdt_patch_run(agent_id)
    WHERE state IN ('dispatching','running','uncertain');
