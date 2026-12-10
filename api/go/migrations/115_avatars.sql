-- Profile pictures for staff users and portal contacts. Uploads are decoded,
-- cropped and re-encoded server-side, so only small 256x256 PNGs are stored.
CREATE TABLE IF NOT EXISTS go_avatar (
 id bigserial PRIMARY KEY,
 user_id integer UNIQUE REFERENCES accounts_user(id) ON DELETE CASCADE,
 contact_id bigint UNIQUE REFERENCES go_service_contact(id) ON DELETE CASCADE,
 data bytea NOT NULL CHECK(octet_length(data) BETWEEN 1 AND 524288),
 etag text NOT NULL,
 updated_at timestamptz NOT NULL DEFAULT now(),
 CHECK((user_id IS NULL) <> (contact_id IS NULL))
);

-- Production: the table belongs to postgres, the API runs as cetvwjar (see 107).
DO $$
BEGIN
 IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='cetvwjar') THEN
  GRANT SELECT, INSERT, UPDATE, DELETE ON go_avatar TO cetvwjar;
  GRANT USAGE, SELECT ON SEQUENCE go_avatar_id_seq TO cetvwjar;
 END IF;
END $$;
