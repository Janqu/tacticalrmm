-- RMM als OIDC-Provider fuer genau einen vorregistrierten Client: den
-- eigenen RustDesk-Server. Getrennt von den MCP-OAuth-Tabellen, damit kein
-- RustDesk-Token je als MCP-Credential gilt.
CREATE TABLE IF NOT EXISTS qdt_rustdesk_oidc (
    id integer PRIMARY KEY CHECK (id = 1),
    client_id text NOT NULL,
    secret_hash text NOT NULL,
    signing_key bytea NOT NULL
);
CREATE TABLE IF NOT EXISTS qdt_rustdesk_oidc_grants (
    id text PRIMARY KEY,
    user_id bigint REFERENCES accounts_user(id) ON DELETE CASCADE,
    redirect_uri text NOT NULL,
    challenge text NOT NULL,
    state text NOT NULL,
    nonce text NOT NULL,
    approved boolean NOT NULL DEFAULT false,
    revoked boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS qdt_rustdesk_oidc_grants_expiry ON qdt_rustdesk_oidc_grants(expires_at);
CREATE TABLE IF NOT EXISTS qdt_rustdesk_oidc_tokens (
    hash text PRIMARY KEY,
    grant_id text NOT NULL REFERENCES qdt_rustdesk_oidc_grants(id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('code','refresh')),
    used boolean NOT NULL DEFAULT false,
    expires_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS qdt_rustdesk_oidc_tokens_grant ON qdt_rustdesk_oidc_tokens(grant_id);
