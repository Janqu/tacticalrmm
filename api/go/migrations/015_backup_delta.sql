ALTER TABLE qdt_backup_run
    ADD COLUMN IF NOT EXISTS bytes_total bigint NOT NULL DEFAULT 0 CHECK (bytes_total >= 0),
    ADD COLUMN IF NOT EXISTS bytes_reused bigint NOT NULL DEFAULT 0 CHECK (bytes_reused >= 0),
    ADD COLUMN IF NOT EXISTS chunks_uploaded bigint NOT NULL DEFAULT 0 CHECK (chunks_uploaded >= 0),
    ADD COLUMN IF NOT EXISTS chunks_reused bigint NOT NULL DEFAULT 0 CHECK (chunks_reused >= 0),
    ADD COLUMN IF NOT EXISTS files_unchanged bigint NOT NULL DEFAULT 0 CHECK (files_unchanged >= 0);
