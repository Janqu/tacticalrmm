-- OPNsense config.xml versions. The file holds secrets (password hashes,
-- VPN keys, certificates): only admins read it, every read is audited.
-- data is the agent's gzip stream sealed with internal/attachcrypt
-- (QDT_ATTACHMENT_KEY, context agent_id + sha256); wrapped_key is the data
-- key wrapped by master key key_id. The API keeps the newest 50 per agent.
CREATE TABLE IF NOT EXISTS qdt_firewall_config (
  id bigserial PRIMARY KEY,
  agent_id integer NOT NULL REFERENCES agents_agent(id) ON DELETE CASCADE,
  sha256 text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
  size integer NOT NULL CHECK (size >= 0),
  modified timestamptz,
  captured_at timestamptz NOT NULL DEFAULT now(),
  captured_by text NOT NULL,
  key_id text NOT NULL,
  wrapped_key bytea NOT NULL,
  data bytea NOT NULL,
  UNIQUE (agent_id, sha256)
);
CREATE INDEX IF NOT EXISTS qdt_firewall_config_agent_captured ON qdt_firewall_config (agent_id, captured_at DESC, id DESC);
