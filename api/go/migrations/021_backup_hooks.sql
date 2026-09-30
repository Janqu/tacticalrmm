ALTER TABLE qdt_backup_profile ADD COLUMN hooks jsonb NOT NULL DEFAULT '{}' CHECK(jsonb_typeof(hooks)='object');
ALTER TABLE qdt_backup_run ADD COLUMN hook_results jsonb NOT NULL DEFAULT '[]' CHECK(jsonb_typeof(hook_results)='array');
