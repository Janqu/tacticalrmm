-- Ticket attachments may live as encrypted objects in S3 (QDT_ATTACHMENT_S3_*).
-- storage: 'db' = bytes in data (as before), 'uploading' = row reserved, object upload
-- in progress (hidden; the janitor removes it after one hour), 's3' = object_key holds the
-- encrypted object, key_id/enc_key the wrapped data key, data is NULL and size the length.
-- Additive and idempotent; existing rows stay 'db'.
ALTER TABLE go_service_portal_screenshot ALTER COLUMN data DROP NOT NULL;
ALTER TABLE go_service_portal_screenshot
 ADD COLUMN IF NOT EXISTS storage text NOT NULL DEFAULT 'db',
 ADD COLUMN IF NOT EXISTS object_key text,
 ADD COLUMN IF NOT EXISTS key_id text,
 ADD COLUMN IF NOT EXISTS enc_key bytea,
 ADD COLUMN IF NOT EXISTS size bigint;
DO $$
BEGIN
 ALTER TABLE go_service_portal_screenshot ADD CONSTRAINT go_service_attachment_storage CHECK (
  (storage = 'db' AND data IS NOT NULL) OR
  (storage = 'uploading' AND data IS NULL AND object_key IS NOT NULL AND size BETWEEN 1 AND 26214400) OR
  (storage = 's3' AND data IS NULL AND object_key IS NOT NULL AND key_id IS NOT NULL AND enc_key IS NOT NULL AND size BETWEEN 1 AND 26214400));
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;
CREATE UNIQUE INDEX IF NOT EXISTS go_service_attachment_object ON go_service_portal_screenshot(object_key) WHERE object_key IS NOT NULL;
CREATE INDEX IF NOT EXISTS go_service_attachment_uploading ON go_service_portal_screenshot(created_at) WHERE storage = 'uploading';
CREATE INDEX IF NOT EXISTS go_service_attachment_in_db ON go_service_portal_screenshot(id) WHERE storage = 'db';
