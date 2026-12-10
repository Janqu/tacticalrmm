-- Customer portal visibility per agent tag. Tags are global and matched case-insensitively,
-- so the key is the lowercased tag. A tag without a row (or visible=false) stays staff-internal:
-- the portal's device groups only list and switch visible tags.
CREATE TABLE IF NOT EXISTS go_portal_tag (
 tag text PRIMARY KEY CHECK (tag = lower(tag) AND tag <> ''),
 visible boolean NOT NULL DEFAULT false,
 updated_by text,
 updated_at timestamptz NOT NULL DEFAULT now()
);
-- Production: the table belongs to postgres, the API runs as cetvwjar (see 107, 109).
DO $$
BEGIN
 IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='cetvwjar') THEN
  GRANT SELECT, INSERT, UPDATE, DELETE ON go_portal_tag TO cetvwjar;
 END IF;
END $$;
