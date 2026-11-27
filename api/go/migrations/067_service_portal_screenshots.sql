CREATE TABLE IF NOT EXISTS go_service_portal_screenshot (
 id bigserial PRIMARY KEY,
 record_id bigint NOT NULL REFERENCES go_service_record(id) ON DELETE CASCADE,
 actor text NOT NULL,
 name text NOT NULL,
 mime text NOT NULL CHECK(mime IN ('image/png','image/jpeg')),
 data bytea NOT NULL CHECK(octet_length(data) BETWEEN 1 AND 5242880),
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS go_service_portal_screenshot_record ON go_service_portal_screenshot(record_id,id);
ALTER TABLE go_service_portal_screenshot ADD COLUMN IF NOT EXISTS request_id uuid;
CREATE UNIQUE INDEX IF NOT EXISTS go_service_portal_screenshot_request ON go_service_portal_screenshot(request_id) WHERE request_id IS NOT NULL;
