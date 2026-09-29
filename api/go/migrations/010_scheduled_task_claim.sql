-- A runtask publication has no execution acknowledgement/idempotency key.
-- Retain each occurrence even after callbacks or TaskResult/config edits.
-- ponytail: one row per occurrence; prune only after a enforced replay cutoff
-- prevents an old --now or reset task from replaying deleted occurrences.
CREATE TABLE IF NOT EXISTS qdt_scheduled_task_claim (
 agent_id integer NOT NULL REFERENCES agents_agent(id) ON DELETE CASCADE,
 task_id bigint NOT NULL REFERENCES autotasks_automatedtask(id) ON DELETE CASCADE,
 occurrence varchar(40) NOT NULL,
 claimed_at timestamptz NOT NULL,
 state text NOT NULL CHECK (state IN ('claimed','published','uncertain','failed')),
 finished_at timestamptz,
 PRIMARY KEY(agent_id,task_id,occurrence)
);
