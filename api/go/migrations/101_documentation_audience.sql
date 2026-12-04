-- Public documentation articles (portal_visible) target customers (portal_client_ids,
-- since 076), sites and devices. Existing rows keep their values; new arrays start empty.
ALTER TABLE go_service_record
 ADD COLUMN IF NOT EXISTS portal_site_ids jsonb NOT NULL DEFAULT '[]'::jsonb,
 ADD COLUMN IF NOT EXISTS portal_agent_ids jsonb NOT NULL DEFAULT '[]'::jsonb;

-- Per-customer switch for the article area in the portal and the QDT Hilfe app.
-- No row means enabled, which preserves the behaviour before this migration.
CREATE TABLE IF NOT EXISTS go_service_portal_client (
 client_id bigint PRIMARY KEY REFERENCES clients_client(id) ON DELETE CASCADE,
 articles_enabled boolean NOT NULL DEFAULT true,
 updated_at timestamptz NOT NULL DEFAULT now()
);
