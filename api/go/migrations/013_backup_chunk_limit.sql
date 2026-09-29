ALTER TABLE qdt_backup_profile DROP CONSTRAINT IF EXISTS qdt_backup_profile_chunk;
ALTER TABLE qdt_backup_profile
    ADD CONSTRAINT qdt_backup_profile_chunk CHECK (chunk_bytes BETWEEN 1048576 AND 10485760);
