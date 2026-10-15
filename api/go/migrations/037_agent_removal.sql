-- No FK: retain removal intent and Mesh node after the agent row is deleted.
CREATE TABLE IF NOT EXISTS go_agent_removal (
 id bigserial PRIMARY KEY,
 agent_pk bigint NOT NULL UNIQUE,
 agent_id text NOT NULL,
 hostname text NOT NULL,
 platform text NOT NULL,
 mesh_node_id text NOT NULL,
 requested_by text NOT NULL,
 stage text NOT NULL DEFAULT 'pending' CHECK(stage IN ('pending','publishing','uncertain','delete','mesh','done')),
 requested_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
 updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP
);
