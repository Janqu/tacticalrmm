-- Device credentials. Password and note are one JSON secret, sealed with the attachment
-- keyring (internal/attachcrypt, QDT_ATTACHMENT_KEY) and bound to "device-credential:<id>".
-- Label, username and URL stay plaintext so they can be listed and searched.
-- Visibility: shared (customer admins of the asset's client and staff) or internal (staff).
CREATE TABLE IF NOT EXISTS go_inventory_asset_credential (
 id bigserial PRIMARY KEY,
 asset_id integer NOT NULL REFERENCES qdt_inventory_asset(id) ON DELETE CASCADE,
 label text NOT NULL CHECK (length(btrim(label)) BETWEEN 1 AND 200),
 username text NOT NULL DEFAULT '' CHECK (length(username) <= 200),
 url text NOT NULL DEFAULT '' CHECK (length(url) <= 500),
 visibility text NOT NULL CHECK (visibility IN ('shared','internal')),
 secret_ciphertext bytea NOT NULL CHECK (octet_length(secret_ciphertext) > 0),
 secret_key_id text NOT NULL,
 secret_wrapped bytea NOT NULL,
 created_by text NOT NULL,
 created_by_contact_id bigint REFERENCES go_service_contact(id) ON DELETE SET NULL,
 created_by_user_id integer REFERENCES accounts_user(id) ON DELETE SET NULL,
 updated_by text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS go_inventory_asset_credential_asset ON go_inventory_asset_credential(asset_id, id);

ALTER TABLE accounts_role ADD COLUMN IF NOT EXISTS can_view_device_credentials boolean NOT NULL DEFAULT false;
-- Production: the new table and accounts_role belong to postgres, the API runs as cetvwjar (see 107, 109).
DO $$
BEGIN
 IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='cetvwjar') THEN
  GRANT SELECT, INSERT, UPDATE, DELETE ON go_inventory_asset_credential TO cetvwjar;
  GRANT USAGE, SELECT ON SEQUENCE go_inventory_asset_credential_id_seq TO cetvwjar;
  GRANT SELECT (can_view_device_credentials), INSERT (can_view_device_credentials), UPDATE (can_view_device_credentials) ON accounts_role TO cetvwjar;
 END IF;
END $$;
