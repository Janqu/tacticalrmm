CREATE TABLE IF NOT EXISTS qdt_backup_profile (
    id bigserial PRIMARY KEY,
    agent_id bigint NOT NULL REFERENCES agents_agent(id) ON DELETE CASCADE,
    name text NOT NULL DEFAULT 'Default',
    enabled boolean NOT NULL DEFAULT true,
    repo_id uuid NOT NULL,
    paths jsonb NOT NULL DEFAULT '[]'::jsonb,
    excludes jsonb NOT NULL DEFAULT '[]'::jsonb,
    schedule text NOT NULL DEFAULT '',
    retention_days integer NOT NULL DEFAULT 30,
    chunk_bytes integer NOT NULL DEFAULT 8388608,
    version integer NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT qdt_backup_profile_agent_name UNIQUE (agent_id, name),
    CONSTRAINT qdt_backup_profile_repo_id UNIQUE (repo_id),
    CONSTRAINT qdt_backup_profile_paths_array CHECK (jsonb_typeof(paths) = 'array'),
    CONSTRAINT qdt_backup_profile_excludes_array CHECK (jsonb_typeof(excludes) = 'array'),
    CONSTRAINT qdt_backup_profile_retention CHECK (retention_days BETWEEN 1 AND 3650),
    CONSTRAINT qdt_backup_profile_chunk CHECK (chunk_bytes BETWEEN 1048576 AND 67108864)
);

CREATE TABLE IF NOT EXISTS qdt_backup_run (
    id bigserial PRIMARY KEY,
    profile_id bigint NOT NULL REFERENCES qdt_backup_profile(id) ON DELETE CASCADE,
    agent_id bigint NOT NULL REFERENCES agents_agent(id) ON DELETE CASCADE,
    status text NOT NULL DEFAULT 'queued',
    trigger text NOT NULL DEFAULT 'manual',
    started_by_id bigint REFERENCES accounts_user(id) ON DELETE SET NULL,
    snapshot_id text NOT NULL DEFAULT '',
    bytes_uploaded bigint NOT NULL DEFAULT 0,
    files integer NOT NULL DEFAULT 0,
    exit_code integer,
    error text NOT NULL DEFAULT '',
    log_tail text NOT NULL DEFAULT '',
    started_at timestamptz,
    finished_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT qdt_backup_run_status CHECK (status IN ('queued', 'running', 'success', 'failed'))
);

CREATE INDEX IF NOT EXISTS qdt_backup_profile_agent_idx ON qdt_backup_profile(agent_id);
CREATE INDEX IF NOT EXISTS qdt_backup_run_profile_idx ON qdt_backup_run(profile_id);
CREATE INDEX IF NOT EXISTS qdt_backup_run_agent_created_idx ON qdt_backup_run(agent_id, created_at DESC);

CREATE TABLE IF NOT EXISTS qdt_backup_blob (
    repo_id uuid NOT NULL,
    blob_id text NOT NULL,
    size integer NOT NULL,
    content bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (repo_id, blob_id),
    CONSTRAINT qdt_backup_blob_id CHECK (blob_id ~ '^[a-f0-9]{64}$'),
    CONSTRAINT qdt_backup_blob_size CHECK (size BETWEEN 1 AND 10485760)
);

CREATE TABLE IF NOT EXISTS qdt_backup_manifest (
    run_id bigint PRIMARY KEY REFERENCES qdt_backup_run(id) ON DELETE CASCADE,
    repo_id uuid NOT NULL,
    size integer NOT NULL,
    content bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT qdt_backup_manifest_size CHECK (size BETWEEN 1 AND 10485760)
);
