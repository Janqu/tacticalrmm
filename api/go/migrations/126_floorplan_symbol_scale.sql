-- Size factor for device, rack and socket symbols of a floor plan (1 = default size).
ALTER TABLE go_inventory_floorplan ADD COLUMN IF NOT EXISTS symbol_scale double precision NOT NULL DEFAULT 1
 CHECK (symbol_scale >= 0.25 AND symbol_scale <= 4);
