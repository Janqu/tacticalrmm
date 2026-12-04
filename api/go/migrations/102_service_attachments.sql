-- Ticket attachments from the customer portal and the QDT Hilfe app (screenshots,
-- files, device diagnosis) share the screenshot table and carry a ClamAV verdict.
-- Additive and idempotent: existing rows become kind 'screenshot' and are scanned
-- by the API worker; the old binary keeps reading id/name/mime/data.
ALTER TABLE go_service_portal_screenshot DROP CONSTRAINT IF EXISTS go_service_portal_screenshot_mime_check;
ALTER TABLE go_service_portal_screenshot DROP CONSTRAINT IF EXISTS go_service_portal_screenshot_data_check;
ALTER TABLE go_service_portal_screenshot
 ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT 'screenshot',
 ADD COLUMN IF NOT EXISTS scan_status text NOT NULL DEFAULT 'pending',
 ADD COLUMN IF NOT EXISTS scan_signature text NOT NULL DEFAULT '',
 ADD COLUMN IF NOT EXISTS scan_attempts integer NOT NULL DEFAULT 0,
 ADD COLUMN IF NOT EXISTS scanned_at timestamptz;
DO $$
BEGIN
 ALTER TABLE go_service_portal_screenshot ADD CONSTRAINT go_service_attachment_data CHECK (octet_length(data) BETWEEN 1 AND 26214400);
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;
DO $$
BEGIN
 ALTER TABLE go_service_portal_screenshot ADD CONSTRAINT go_service_attachment_kind CHECK (kind IN ('screenshot','file','diagnosis'));
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;
DO $$
BEGIN
 ALTER TABLE go_service_portal_screenshot ADD CONSTRAINT go_service_attachment_scan CHECK (scan_status IN ('pending','clean','infected','unscanned','too_large'));
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;
CREATE INDEX IF NOT EXISTS go_service_attachment_scan_queue ON go_service_portal_screenshot(id) WHERE scan_status IN ('pending','unscanned');
