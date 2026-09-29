-- A new date rearms a reminder; failed/abandoned SMTP claims for the unchanged
-- date require manual review rather than an automatic, possibly duplicate send.
CREATE TABLE IF NOT EXISTS qdt_inventory_digest_claim (
 asset_id bigint NOT NULL REFERENCES qdt_inventory_asset(id) ON DELETE CASCADE,
 kind text NOT NULL CHECK (kind IN ('warranty', 'maintenance')),
 due_date date NOT NULL,
 batch_id uuid NOT NULL,
 state text NOT NULL CHECK (state IN ('sending', 'sent', 'failed')),
 attempted_at timestamptz NOT NULL,
 completed_at timestamptz,
 PRIMARY KEY (asset_id, kind)
);
CREATE INDEX IF NOT EXISTS qdt_inventory_digest_batch ON qdt_inventory_digest_claim(batch_id);
