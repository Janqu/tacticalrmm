-- Widerrufbare Installer-Token: jedes neue qdti1-Token (ohne Easy Setup) trägt
-- die id als Nonce. Ältere Token ohne Nonce bleiben bis zu ihrem Ablauf
-- (höchstens 30 Tage) gültig.
CREATE TABLE IF NOT EXISTS qdt_installer_token (
 id uuid PRIMARY KEY,
 user_id integer NOT NULL REFERENCES accounts_user(id) ON DELETE CASCADE,
 site_id integer NOT NULL REFERENCES clients_site(id) ON DELETE CASCADE,
 client_id integer NOT NULL,
 monitoring_type varchar(16) NOT NULL,
 created_by varchar(150) NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz NOT NULL,
 revoked_at timestamptz,
 revoked_by varchar(150),
 use_count integer NOT NULL DEFAULT 0 CHECK (use_count >= 0),
 max_uses integer CHECK (max_uses BETWEEN 1 AND 10000),
 last_used_at timestamptz,
 CHECK (max_uses IS NULL OR use_count <= max_uses)
);
CREATE INDEX IF NOT EXISTS qdt_installer_token_site ON qdt_installer_token(site_id, created_at DESC);
