-- Device notes. Visibility: shared (customer admins of the asset's client and staff),
-- internal (staff only; customers never learn it exists), customer (customer admins;
-- staff see only that it exists unless their role has can_view_customer_private_notes).
CREATE TABLE IF NOT EXISTS go_inventory_asset_note (
 id bigserial PRIMARY KEY,
 asset_id integer NOT NULL REFERENCES qdt_inventory_asset(id) ON DELETE CASCADE,
 body text NOT NULL CHECK (length(btrim(body)) > 0 AND length(body) <= 4000),
 visibility text NOT NULL CHECK (visibility IN ('shared','internal','customer')),
 created_by text NOT NULL,
 created_by_contact_id bigint REFERENCES go_service_contact(id) ON DELETE SET NULL,
 created_by_user_id integer REFERENCES accounts_user(id) ON DELETE SET NULL,
 updated_by text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS go_inventory_asset_note_asset ON go_inventory_asset_note(asset_id, id);

ALTER TABLE accounts_role ADD COLUMN IF NOT EXISTS can_view_customer_private_notes boolean NOT NULL DEFAULT false;
-- Production: the new table and accounts_role belong to postgres, the API runs as cetvwjar (see 107, 109).
DO $$
BEGIN
 IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='cetvwjar') THEN
  GRANT SELECT, INSERT, UPDATE, DELETE ON go_inventory_asset_note TO cetvwjar;
  GRANT USAGE, SELECT ON SEQUENCE go_inventory_asset_note_id_seq TO cetvwjar;
  GRANT SELECT (can_view_customer_private_notes), INSERT (can_view_customer_private_notes), UPDATE (can_view_customer_private_notes) ON accounts_role TO cetvwjar;
 END IF;
END $$;
