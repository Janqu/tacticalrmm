ALTER TABLE qdt_backup_profile ADD COLUMN IF NOT EXISTS replica_agent_id bigint REFERENCES agents_agent(id) ON DELETE SET NULL;
ALTER TABLE qdt_backup_profile ADD COLUMN IF NOT EXISTS replica_path text NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS qdt_backup_replica (
    run_id bigint PRIMARY KEY REFERENCES qdt_backup_run(id) ON DELETE CASCADE,
    agent_id bigint NOT NULL REFERENCES agents_agent(id) ON DELETE RESTRICT,
    repo_id uuid NOT NULL,
    path text NOT NULL,
    status text NOT NULL DEFAULT 'queued' CHECK(status IN ('queued','running','failed','success')),
    lease uuid,
    retry_at timestamptz NOT NULL DEFAULT now(),
    bytes_copied bigint NOT NULL DEFAULT 0 CHECK(bytes_copied >= 0),
    error text NOT NULL DEFAULT '',
    finished_at timestamptz
);
CREATE INDEX IF NOT EXISTS qdt_backup_replica_pending ON qdt_backup_replica(agent_id,retry_at) WHERE status <> 'success';
