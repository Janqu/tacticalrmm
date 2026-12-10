-- Patch panels and power distribution boards of a floor plan. Sockets in rooms
-- reference a panel and port; the API validates kind, port range and uniqueness.
ALTER TABLE go_inventory_floorplan ADD COLUMN IF NOT EXISTS panels jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(panels) = 'array');
