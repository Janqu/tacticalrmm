CREATE TABLE IF NOT EXISTS go_inventory_floorplan (
    id bigserial PRIMARY KEY,
    site_id integer NOT NULL REFERENCES clients_site(id) ON DELETE CASCADE,
    name varchar(120) NOT NULL,
    building varchar(120) NOT NULL DEFAULT '',
    width double precision NOT NULL CHECK (width BETWEEN 100 AND 10000),
    height double precision NOT NULL CHECK (height BETWEEN 100 AND 10000),
    rooms jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(rooms) = 'array'),
    version bigint NOT NULL DEFAULT 1,
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS go_inventory_floorplan_site ON go_inventory_floorplan(site_id);

-- Physical locations are unique; future logical network diagrams must not use this table.
CREATE TABLE IF NOT EXISTS go_inventory_placement (
    asset_id bigint PRIMARY KEY REFERENCES qdt_inventory_asset(id) ON DELETE CASCADE,
    plan_id bigint NOT NULL REFERENCES go_inventory_floorplan(id) ON DELETE CASCADE,
    room_id varchar(64) NOT NULL DEFAULT '',
    x double precision NOT NULL CHECK (x BETWEEN 0 AND 10000),
    y double precision NOT NULL CHECK (y BETWEEN 0 AND 10000)
);
CREATE INDEX IF NOT EXISTS go_inventory_placement_plan ON go_inventory_placement(plan_id);

-- A site move invalidates the physical location, without altering free-text inventory notes.
CREATE OR REPLACE FUNCTION go_inventory_clear_placement() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.site_id IS DISTINCT FROM OLD.site_id THEN
        DELETE FROM go_inventory_placement WHERE asset_id = NEW.id;
    END IF;
    RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS go_inventory_clear_placement ON qdt_inventory_asset;
CREATE TRIGGER go_inventory_clear_placement AFTER UPDATE OF site_id ON qdt_inventory_asset
FOR EACH ROW EXECUTE FUNCTION go_inventory_clear_placement();
