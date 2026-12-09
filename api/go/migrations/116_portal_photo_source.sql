-- Device photos shown in the portal: 'plan' (staff floor-plan photo) or
-- 'portal' (customer upload). NULL stays internal (labels, password stickers).
ALTER TABLE qdt_inventory_assetattachment ADD COLUMN IF NOT EXISTS source text CHECK(source IN ('plan','portal'));
