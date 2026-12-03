CREATE TABLE IF NOT EXISTS qdt_backup_control_connection (
 site_id bigint PRIMARY KEY REFERENCES clients_site(id) ON DELETE CASCADE,
 name text NOT NULL,
 base_url text NOT NULL,
 tenant text NOT NULL,
 enabled boolean NOT NULL DEFAULT false,
 token_cipher text NOT NULL,
 ca_pem text NOT NULL DEFAULT '',
 version bigint NOT NULL DEFAULT 1,
 UNIQUE(base_url,tenant)
);
