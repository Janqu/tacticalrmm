CREATE TABLE IF NOT EXISTS qdt_mcp_oauth_clients (
    id text PRIMARY KEY,
    name text NOT NULL,
    redirect_uris jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS qdt_mcp_oauth_grants (
    id text PRIMARY KEY,
    client_id text NOT NULL REFERENCES qdt_mcp_oauth_clients(id) ON DELETE CASCADE,
    user_id bigint REFERENCES accounts_user(id) ON DELETE CASCADE,
    redirect_uri text NOT NULL,
    challenge text NOT NULL,
    state text NOT NULL,
    approved boolean NOT NULL DEFAULT false,
    revoked boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS qdt_mcp_oauth_grants_user ON qdt_mcp_oauth_grants(user_id);
CREATE INDEX IF NOT EXISTS qdt_mcp_oauth_grants_expiry ON qdt_mcp_oauth_grants(expires_at);
CREATE TABLE IF NOT EXISTS qdt_mcp_oauth_tokens (
    hash text PRIMARY KEY,
    grant_id text NOT NULL REFERENCES qdt_mcp_oauth_grants(id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('code','access','refresh')),
    used boolean NOT NULL DEFAULT false,
    expires_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS qdt_mcp_oauth_tokens_grant ON qdt_mcp_oauth_tokens(grant_id);
