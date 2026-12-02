-- Ordered auto-assignment rules for new, unassigned tickets; the first enabled match wins.
-- Empty condition fields match everything. round_robin rotates after last_user_id.
CREATE TABLE IF NOT EXISTS go_service_assignment_rule (
 id bigserial PRIMARY KEY,
 position integer NOT NULL,
 name text NOT NULL CHECK(length(name) BETWEEN 1 AND 120),
 enabled boolean NOT NULL DEFAULT true,
 client_id integer REFERENCES clients_client(id) ON DELETE CASCADE,
 site_id integer REFERENCES clients_site(id) ON DELETE CASCADE,
 ticket_type text NOT NULL DEFAULT '' CHECK(ticket_type IN ('','question','incident','problem','task')),
 priority text NOT NULL DEFAULT '' CHECK(priority IN ('','low','normal','high','urgent')),
 channel text NOT NULL DEFAULT '' CHECK(channel IN ('','staff','email','portal','whatsapp','telegram','rmm','flow')),
 keywords jsonb NOT NULL DEFAULT '[]',
 team text NOT NULL DEFAULT '',
 assignee_id integer REFERENCES accounts_user(id) ON DELETE SET NULL,
 round_robin jsonb NOT NULL DEFAULT '[]',
 last_user_id integer,
 CHECK(assignee_id IS NULL OR round_robin='[]'::jsonb)
);
CREATE INDEX IF NOT EXISTS go_service_assignment_rule_order ON go_service_assignment_rule(position,id);
