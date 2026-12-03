-- Protection plans for many devices. Profiles, schedules and backups stay in the controllers.
CREATE TABLE IF NOT EXISTS qdt_backup_control_plan (
 id uuid PRIMARY KEY,
 name text NOT NULL,
 settings jsonb NOT NULL,
 version bigint NOT NULL DEFAULT 1,
 created_by bigint NOT NULL,
 updated_at timestamptz NOT NULL DEFAULT now()
);
-- agent_id has no foreign key: a removed device must not hide that its profile still exists.
CREATE TABLE IF NOT EXISTS qdt_backup_control_plan_member (
 plan_id uuid NOT NULL REFERENCES qdt_backup_control_plan(id) ON DELETE CASCADE,
 site_id bigint NOT NULL REFERENCES clients_site(id) ON DELETE CASCADE,
 agent_id text NOT NULL,
 profile_id text,
 -- The device holds the key of this profile. Passwords and keys are never stored.
 key_ready boolean NOT NULL DEFAULT false,
 -- Set before the profile is created; NULL proves that no unrecorded profile can exist.
 attempted_at timestamptz,
 applied_version bigint NOT NULL DEFAULT 0,
 last_state text NOT NULL DEFAULT '',
 last_error text NOT NULL DEFAULT '',
 PRIMARY KEY (plan_id, agent_id)
);
CREATE INDEX IF NOT EXISTS qdt_backup_control_plan_member_site ON qdt_backup_control_plan_member(site_id, profile_id);
