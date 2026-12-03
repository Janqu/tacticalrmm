-- One backup controller may be managed from here: the RMM creates its tenants and tokens.
CREATE TABLE IF NOT EXISTS qdt_backup_control_admin (
 id integer PRIMARY KEY CHECK (id = 1),
 base_url text NOT NULL,
 token_cipher text NOT NULL,
 ca_pem text NOT NULL DEFAULT '',
 -- Part of every tenant name, so two RMM servers never share a tenant.
 instance text NOT NULL,
 version bigint NOT NULL DEFAULT 1
);
-- Facts about site connections. base_url and tenant are set for managed ones only;
-- a manual change of the connection ends that match and thereby the management.
CREATE TABLE IF NOT EXISTS qdt_backup_control_site (
 site_id bigint PRIMARY KEY REFERENCES clients_site(id) ON DELETE CASCADE,
 base_url text NOT NULL DEFAULT '',
 tenant text NOT NULL DEFAULT '',
 token_id text NOT NULL DEFAULT '',
 token_issued_at timestamptz,
 test_version bigint NOT NULL DEFAULT 0,
 tested_at timestamptz,
 test_error text NOT NULL DEFAULT ''
);
