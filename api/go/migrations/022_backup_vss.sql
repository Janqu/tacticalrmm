ALTER TABLE qdt_backup_profile ADD COLUMN vss_mode text NOT NULL DEFAULT 'off' CHECK (vss_mode IN ('off','required'));
ALTER TABLE qdt_backup_run ADD COLUMN vss_result jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(vss_result) = 'object');
