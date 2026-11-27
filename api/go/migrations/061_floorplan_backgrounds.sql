CREATE TABLE IF NOT EXISTS go_inventory_planbackground (
    id bigserial PRIMARY KEY,
    plan_id bigint NOT NULL REFERENCES go_inventory_floorplan(id) ON DELETE CASCADE,
    name varchar(255) NOT NULL,
    encrypted_content bytea NOT NULL,
    size integer NOT NULL CHECK(size BETWEEN 1 AND 10485760),
    width integer NOT NULL CHECK(width BETWEEN 1 AND 8192),
    height integer NOT NULL CHECK(height BETWEEN 1 AND 8192),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS go_inventory_planbackground_plan ON go_inventory_planbackground(plan_id);
ALTER TABLE go_inventory_floorplan ADD COLUMN IF NOT EXISTS background_id bigint REFERENCES go_inventory_planbackground(id) ON DELETE SET NULL;
ALTER TABLE go_inventory_floorplan ADD COLUMN IF NOT EXISTS background_opacity double precision NOT NULL DEFAULT 1 CHECK(background_opacity BETWEEN 0 AND 1);
