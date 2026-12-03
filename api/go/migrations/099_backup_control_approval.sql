-- Recovery work ordered through the RMM. Only this is handed to devices. run_id is
-- unknown until the controller answered; lease_hash binds the order to one claim.
CREATE TABLE IF NOT EXISTS qdt_backup_control_task (
 id bigserial PRIMARY KEY,
 base_url text NOT NULL,
 tenant text NOT NULL,
 agent_id text NOT NULL,
 digest text NOT NULL,
 run_id bigint,
 lease_hash text NOT NULL DEFAULT '',
 created_by text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS qdt_backup_control_task_run ON qdt_backup_control_task(base_url,tenant,run_id) WHERE run_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS qdt_backup_control_task_open ON qdt_backup_control_task(base_url,tenant,digest) WHERE run_id IS NULL;
-- What the RMM last wrote for a profile. pending: sent, but not confirmed.
CREATE TABLE IF NOT EXISTS qdt_backup_control_profile (
 base_url text NOT NULL,
 tenant text NOT NULL,
 profile_id text NOT NULL,
 settings jsonb,
 pending jsonb,
 -- Set only by someone who may edit the core settings.
 data_url text NOT NULL DEFAULT '',
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (base_url,tenant,profile_id)
);
-- Scripts handed out, once per run. A lost answer is repeated under the same lease.
CREATE TABLE IF NOT EXISTS qdt_backup_control_hook_run (
 base_url text NOT NULL,
 tenant text NOT NULL,
 run_id bigint NOT NULL,
 profile_id text NOT NULL,
 lease_hash text NOT NULL,
 delivered_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (base_url,tenant,run_id)
);
CREATE INDEX IF NOT EXISTS qdt_backup_control_hook_run_profile ON qdt_backup_control_hook_run(base_url,tenant,profile_id,delivered_at);
-- Scripts belong to the connection they were set up for.
ALTER TABLE qdt_backup_control_hook ADD COLUMN IF NOT EXISTS base_url text NOT NULL DEFAULT '';
ALTER TABLE qdt_backup_control_hook ADD COLUMN IF NOT EXISTS tenant text NOT NULL DEFAULT '';
ALTER TABLE qdt_backup_control_hook ADD COLUMN IF NOT EXISTS version bigint NOT NULL DEFAULT 1;
UPDATE qdt_backup_control_hook h SET base_url=c.base_url,tenant=c.tenant FROM qdt_backup_control_connection c WHERE c.site_id=h.site_id AND h.base_url='';
-- The customer a site rule was written for; a site that moved is not reported on.
ALTER TABLE qdt_backup_notify_rule ADD COLUMN IF NOT EXISTS site_client_id bigint;
UPDATE qdt_backup_notify_rule r SET site_client_id=x.client_id FROM clients_site x WHERE x.id=r.site_id AND r.site_client_id IS NULL;
ALTER TABLE qdt_backup_notify_outbox ADD COLUMN IF NOT EXISTS requested_by text NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS qdt_backup_notify_outbox_test ON qdt_backup_notify_outbox(requested_by,created_at) WHERE kind='test';
