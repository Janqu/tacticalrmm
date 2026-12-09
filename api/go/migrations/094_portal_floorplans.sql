-- Customer admins may view and edit floor plans that staff explicitly shared.
-- Both flags default to off so existing contacts and plans stay internal.
ALTER TABLE go_service_contact ADD COLUMN IF NOT EXISTS customer_admin boolean NOT NULL DEFAULT false;
ALTER TABLE go_inventory_floorplan ADD COLUMN IF NOT EXISTS customer_shared boolean NOT NULL DEFAULT false;
