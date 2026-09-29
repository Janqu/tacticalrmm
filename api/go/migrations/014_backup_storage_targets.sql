CREATE TABLE IF NOT EXISTS qdt_backup_storage (
    id bigserial PRIMARY KEY,
    name text NOT NULL,
    enabled boolean NOT NULL DEFAULT true,
    endpoint text NOT NULL DEFAULT '',
    region text NOT NULL DEFAULT '',
    bucket text NOT NULL DEFAULT '',
    access_key text NOT NULL DEFAULT '',
    secret_key text NOT NULL DEFAULT '',
    prefix text NOT NULL DEFAULT '',
    version integer NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT qdt_backup_storage_name UNIQUE (name)
);

ALTER TABLE qdt_backup_profile
    ADD COLUMN IF NOT EXISTS storage_id bigint REFERENCES qdt_backup_storage(id) ON DELETE SET NULL;

CREATE INDEX IF NOT EXISTS qdt_backup_profile_storage_idx ON qdt_backup_profile(storage_id);

ALTER TABLE qdt_backup_run DROP CONSTRAINT IF EXISTS qdt_backup_run_status;
ALTER TABLE qdt_backup_run
    ADD CONSTRAINT qdt_backup_run_status CHECK (status IN ('queued', 'running', 'success', 'failed', 'canceled'));
