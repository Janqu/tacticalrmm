CREATE TABLE IF NOT EXISTS go_automation_flow (
 id bigserial PRIMARY KEY,
 owner_id bigint NOT NULL,
 name text NOT NULL,
 graph jsonb NOT NULL,
 layout jsonb NOT NULL DEFAULT '{}',
 agent_ids jsonb NOT NULL DEFAULT '[]',
 draft_revision bigint NOT NULL DEFAULT 1,
 version integer NOT NULL DEFAULT 0,
 enabled boolean NOT NULL DEFAULT false,
 activated_at timestamptz,
 webhook_hash bytea
);

CREATE TABLE IF NOT EXISTS go_automation_flow_version (
 flow_id bigint NOT NULL REFERENCES go_automation_flow(id),
 version integer NOT NULL CHECK (version > 0),
 graph jsonb NOT NULL,
 agent_ids jsonb NOT NULL,
 check_snapshots jsonb NOT NULL DEFAULT '{}',
 publisher_id bigint NOT NULL,
 published_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (flow_id, version)
);

CREATE TABLE IF NOT EXISTS go_automation_flow_run (
 id bigserial PRIMARY KEY,
 flow_id bigint NOT NULL,
 version integer NOT NULL,
 agent_id text NOT NULL,
 actor_id bigint NOT NULL,
 trigger text NOT NULL CHECK (trigger IN ('manual','schedule','alarm','webhook')),
 event_key text,
 context jsonb NOT NULL DEFAULT '{}',
 status text NOT NULL CHECK (status IN ('queued','running','waiting','aborting','succeeded','failed','suspended','unknown','aborted')) DEFAULT 'queued',
 current_node text NOT NULL,
 message text NOT NULL DEFAULT '',
 due_at timestamptz NOT NULL DEFAULT now(),
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 FOREIGN KEY (flow_id,version) REFERENCES go_automation_flow_version(flow_id,version),
 UNIQUE (flow_id,version,agent_id,trigger,event_key)
);
CREATE UNIQUE INDEX IF NOT EXISTS go_flow_one_active_run ON go_automation_flow_run(agent_id) WHERE status IN ('queued','running','waiting','aborting');
CREATE UNIQUE INDEX IF NOT EXISTS go_flow_webhook_event ON go_automation_flow_run(flow_id,event_key) WHERE trigger='webhook';
CREATE INDEX IF NOT EXISTS go_flow_run_due ON go_automation_flow_run(due_at,id) WHERE status IN ('queued','running','waiting','aborting');

CREATE TABLE IF NOT EXISTS go_automation_flow_step (
 run_id bigint NOT NULL REFERENCES go_automation_flow_run(id),
 node_id text NOT NULL,
 status text NOT NULL,
 output jsonb NOT NULL DEFAULT '{}',
 message text NOT NULL DEFAULT '',
 started_at timestamptz NOT NULL DEFAULT now(),
 finished_at timestamptz,
 PRIMARY KEY (run_id,node_id)
);

ALTER TABLE checks_checkresult ADD COLUMN IF NOT EXISTS flow_episode_started_at timestamptz;
ALTER TABLE go_automation_flow ADD COLUMN IF NOT EXISTS next_schedule_at timestamptz;
CREATE TABLE IF NOT EXISTS go_automation_flow_alarm (
 id bigserial PRIMARY KEY,
 flow_id bigint NOT NULL,
 version integer NOT NULL,
 agent_id text NOT NULL,
 check_id bigint NOT NULL,
 alert_id bigint,
 episode_started_at timestamptz NOT NULL,
 FOREIGN KEY (flow_id,version) REFERENCES go_automation_flow_version(flow_id,version),
 UNIQUE(flow_id,version,agent_id,check_id,episode_started_at)
);
CREATE INDEX IF NOT EXISTS go_flow_next_schedule ON go_automation_flow(next_schedule_at,id) WHERE enabled;
