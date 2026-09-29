CREATE TABLE IF NOT EXISTS qdt_backup_restore (
 id bigserial PRIMARY KEY,
 run_id bigint NOT NULL REFERENCES qdt_backup_run(id) ON DELETE CASCADE,
 agent_id bigint NOT NULL REFERENCES agents_agent(id) ON DELETE CASCADE,
 status text NOT NULL DEFAULT 'queued' CHECK(status IN ('queued','running','success','failed','canceled')),
 destination text NOT NULL DEFAULT '',
 files bigint NOT NULL DEFAULT 0 CHECK(files>=0),
 bytes_restored bigint NOT NULL DEFAULT 0 CHECK(bytes_restored>=0),
 error text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS qdt_backup_restore_run ON qdt_backup_restore(run_id,created_at DESC);
