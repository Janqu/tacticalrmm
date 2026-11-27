ALTER TABLE go_service_record ADD COLUMN IF NOT EXISTS template_public boolean NOT NULL DEFAULT false;
ALTER TABLE go_service_record DROP CONSTRAINT IF EXISTS go_service_record_kind_check;
ALTER TABLE go_service_record ADD CONSTRAINT go_service_record_kind_check CHECK(kind IN ('tickets','articles','templates'));
ALTER TABLE go_service_record DROP CONSTRAINT IF EXISTS go_service_record_template_mode_check;
ALTER TABLE go_service_record ADD CONSTRAINT go_service_record_template_mode_check CHECK(NOT template_public OR kind='templates');
ALTER TABLE go_service_record DROP CONSTRAINT IF EXISTS go_service_record_template_length_check;
ALTER TABLE go_service_record ADD CONSTRAINT go_service_record_template_length_check CHECK(kind<>'templates' OR length(body)<=10000);
