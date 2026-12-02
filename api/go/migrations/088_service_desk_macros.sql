-- Reply templates (kind='templates') double as canned responses: owner_id NULL = shared, else personal.
ALTER TABLE go_service_record ADD COLUMN IF NOT EXISTS owner_id integer REFERENCES accounts_user(id) ON DELETE CASCADE;
ALTER TABLE go_service_record DROP CONSTRAINT IF EXISTS go_service_record_owner_check;
ALTER TABLE go_service_record ADD CONSTRAINT go_service_record_owner_check CHECK(owner_id IS NULL OR kind='templates');

-- Macros: a named list of ticket actions, applied in one transaction. owner_id NULL = shared.
CREATE TABLE IF NOT EXISTS go_service_macro (
 id bigserial PRIMARY KEY,
 name text NOT NULL CHECK(length(name) BETWEEN 1 AND 120),
 owner_id integer REFERENCES accounts_user(id) ON DELETE CASCADE,
 actions jsonb NOT NULL DEFAULT '[]' CHECK(jsonb_typeof(actions)='array'),
 updated_at timestamptz NOT NULL DEFAULT now()
);
