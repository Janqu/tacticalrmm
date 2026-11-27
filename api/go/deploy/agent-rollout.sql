BEGIN;
CREATE TABLE IF NOT EXISTS go_agent_rollout (
 id integer PRIMARY KEY CHECK (id=1),
 state jsonb
);
INSERT INTO go_agent_rollout(id,state) VALUES(1,NULL) ON CONFLICT(id) DO NOTHING;
COMMIT;
