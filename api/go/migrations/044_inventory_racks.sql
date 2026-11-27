ALTER TABLE go_inventory_floorplan ADD COLUMN IF NOT EXISTS racks jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(racks) = 'array');
ALTER TABLE go_inventory_placement ADD COLUMN IF NOT EXISTS rack_id varchar(64) NOT NULL DEFAULT '';
ALTER TABLE go_inventory_placement ADD COLUMN IF NOT EXISTS u_start integer NOT NULL DEFAULT 0 CHECK (u_start BETWEEN 0 AND 60);
ALTER TABLE go_inventory_placement ADD COLUMN IF NOT EXISTS u_height integer NOT NULL DEFAULT 0 CHECK (u_height BETWEEN 0 AND 60);
