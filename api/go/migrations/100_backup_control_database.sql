-- What a recovery run does instead of writing files. The controller sees a marker only;
-- the RMM sends the instruction to the device itself, once per run.
CREATE TABLE IF NOT EXISTS qdt_backup_database_restore (
 id uuid PRIMARY KEY,
 site_id bigint NOT NULL REFERENCES clients_site(id) ON DELETE CASCADE,
 agent_id text NOT NULL,
 source_run_id bigint NOT NULL,
 run_id bigint,
 instruction jsonb NOT NULL CHECK (jsonb_typeof(instruction)='object'),
 created_by text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(),
 finished_at timestamptz
);
