-- Real-world scale of a floor plan in meters per plan unit; NULL = not calibrated.
ALTER TABLE go_inventory_floorplan ADD COLUMN IF NOT EXISTS meters_per_unit double precision;
