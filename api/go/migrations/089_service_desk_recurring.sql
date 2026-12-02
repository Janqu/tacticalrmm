-- Recurring tickets: a ticket template plus a calendar schedule in the core default timezone.
-- The API worker claims rows whose next_run_at is due (FOR UPDATE SKIP LOCKED), creates the
-- ticket and advances next_run_at in the same transaction. month_day 0 = last day of the month.
CREATE TABLE IF NOT EXISTS go_service_recurrence (
 id bigserial PRIMARY KEY,
 name text NOT NULL CHECK(length(name) BETWEEN 1 AND 120),
 enabled boolean NOT NULL DEFAULT true,
 site_id integer NOT NULL REFERENCES clients_site(id) ON DELETE CASCADE,
 agent_id integer REFERENCES agents_agent(id) ON DELETE SET NULL,
 title varchar(200) NOT NULL,
 body text NOT NULL,
 priority text NOT NULL DEFAULT 'normal' CHECK(priority IN ('low','normal','high','urgent')),
 ticket_type text NOT NULL DEFAULT 'task',
 team text NOT NULL DEFAULT '',
 assignee_id integer REFERENCES accounts_user(id) ON DELETE SET NULL,
 tags jsonb NOT NULL DEFAULT '[]' CHECK(jsonb_typeof(tags)='array'),
 due_days integer CHECK(due_days BETWEEN 0 AND 365),
 frequency text NOT NULL CHECK(frequency IN ('daily','weekly','monthly')),
 month_interval integer NOT NULL DEFAULT 1 CHECK(month_interval BETWEEN 1 AND 24),
 weekday smallint NOT NULL DEFAULT 0 CHECK(weekday BETWEEN 0 AND 6),
 month_day smallint NOT NULL DEFAULT 1 CHECK(month_day BETWEEN 0 AND 28),
 start_date date NOT NULL,
 skip_if_open boolean NOT NULL DEFAULT false,
 next_run_at timestamptz NOT NULL,
 last_run_at timestamptz,
 last_record_id bigint REFERENCES go_service_record(id) ON DELETE SET NULL,
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS go_service_recurrence_due ON go_service_recurrence(next_run_at) WHERE enabled;

-- Assignment rules can target recurring tickets.
ALTER TABLE go_service_assignment_rule DROP CONSTRAINT IF EXISTS go_service_assignment_rule_channel_check;
ALTER TABLE go_service_assignment_rule ADD CONSTRAINT go_service_assignment_rule_channel_check CHECK(channel IN ('','staff','email','portal','whatsapp','telegram','rmm','flow','recurring'));
