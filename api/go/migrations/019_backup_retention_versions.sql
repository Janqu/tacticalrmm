ALTER TABLE qdt_backup_profile
 ADD COLUMN retention_mode text NOT NULL DEFAULT 'days' CHECK(retention_mode IN ('days','versions')),
 ADD COLUMN retention_versions integer NOT NULL DEFAULT 30 CHECK(retention_versions BETWEEN 1 AND 10000);

ALTER TABLE qdt_backup_profile DROP CONSTRAINT qdt_backup_profile_chunk;
ALTER TABLE qdt_backup_profile ADD CONSTRAINT qdt_backup_profile_chunk CHECK(chunk_bytes BETWEEN 262144 AND 10485760);
ALTER TABLE qdt_backup_profile ALTER COLUMN chunk_bytes SET DEFAULT 1048576;
