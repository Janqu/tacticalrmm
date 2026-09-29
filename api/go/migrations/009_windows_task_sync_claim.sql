-- A lost scheduler reply can follow an already executed onboarding task.
-- These claims outlive TaskResult sync_status edits; never expire/retry them.
-- Remove a retained claim only after checking the actual task on the agent.
CREATE TABLE IF NOT EXISTS qdt_windows_task_sync_claim (
 agent_id integer NOT NULL REFERENCES agents_agent(id) ON DELETE CASCADE,
 task_id bigint NOT NULL REFERENCES autotasks_automatedtask(id) ON DELETE CASCADE,
 claimed_at timestamptz NOT NULL,
 PRIMARY KEY(agent_id,task_id)
);
