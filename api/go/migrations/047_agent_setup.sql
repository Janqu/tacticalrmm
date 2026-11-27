CREATE TABLE IF NOT EXISTS qdt_agent_setup (
 id_hash text PRIMARY KEY CHECK (length(id_hash)=64),
 user_id bigint NOT NULL REFERENCES accounts_user(id) ON DELETE CASCADE,
 scope jsonb NOT NULL,
 expires_at timestamptz NOT NULL,
 consumed_at timestamptz
);
CREATE INDEX IF NOT EXISTS qdt_agent_setup_expires ON qdt_agent_setup(expires_at);
