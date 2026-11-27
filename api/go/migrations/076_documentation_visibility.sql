ALTER TABLE go_service_record
 ADD COLUMN IF NOT EXISTS portal_client_ids jsonb NOT NULL DEFAULT '[]'::jsonb,
 ADD COLUMN IF NOT EXISTS article_software_name text NOT NULL DEFAULT '';
