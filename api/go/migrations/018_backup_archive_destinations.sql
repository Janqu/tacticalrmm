-- Keep ownership and encrypted recovery metadata independently of the device.
ALTER TABLE qdt_backup_profile
 ADD COLUMN IF NOT EXISTS site_id bigint REFERENCES clients_site(id) ON DELETE RESTRICT,
 ADD COLUMN IF NOT EXISTS source_agent text NOT NULL DEFAULT '',
 ADD COLUMN IF NOT EXISTS source_hostname text NOT NULL DEFAULT '',
 ADD COLUMN IF NOT EXISTS archived_at timestamptz,
 ADD COLUMN IF NOT EXISTS recovery_package text NOT NULL DEFAULT '';
UPDATE qdt_backup_profile p SET site_id=a.site_id,source_agent=a.agent_id,source_hostname=a.hostname
 FROM agents_agent a WHERE p.agent_id=a.id AND p.site_id IS NULL;
ALTER TABLE qdt_backup_profile ALTER COLUMN site_id SET NOT NULL;
ALTER TABLE qdt_backup_profile ALTER COLUMN agent_id DROP NOT NULL;
ALTER TABLE qdt_backup_profile DROP CONSTRAINT qdt_backup_profile_agent_id_fkey;
ALTER TABLE qdt_backup_profile ADD CONSTRAINT qdt_backup_profile_agent_id_fkey FOREIGN KEY(agent_id) REFERENCES agents_agent(id) ON DELETE SET NULL;
ALTER TABLE qdt_backup_run ALTER COLUMN agent_id DROP NOT NULL;
ALTER TABLE qdt_backup_run DROP CONSTRAINT qdt_backup_run_agent_id_fkey;
ALTER TABLE qdt_backup_run ADD CONSTRAINT qdt_backup_run_agent_id_fkey FOREIGN KEY(agent_id) REFERENCES agents_agent(id) ON DELETE SET NULL;
ALTER TABLE qdt_backup_restore ALTER COLUMN agent_id DROP NOT NULL;
ALTER TABLE qdt_backup_restore DROP CONSTRAINT qdt_backup_restore_agent_id_fkey;
ALTER TABLE qdt_backup_restore ADD CONSTRAINT qdt_backup_restore_agent_id_fkey FOREIGN KEY(agent_id) REFERENCES agents_agent(id) ON DELETE SET NULL;

CREATE OR REPLACE FUNCTION qdt_backup_profile_identity() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP='INSERT' THEN
  SELECT site_id,agent_id,hostname INTO NEW.site_id,NEW.source_agent,NEW.source_hostname FROM agents_agent WHERE id=NEW.agent_id;
 ELSIF NEW.agent_id IS NULL THEN
  NEW.archived_at=COALESCE(NEW.archived_at,now()); NEW.enabled=false;
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER qdt_backup_profile_identity BEFORE INSERT OR UPDATE ON qdt_backup_profile FOR EACH ROW EXECUTE FUNCTION qdt_backup_profile_identity();

CREATE TABLE qdt_backup_destination (
 id bigserial PRIMARY KEY,
 agent_id bigint NOT NULL REFERENCES agents_agent(id) ON DELETE RESTRICT,
 name text NOT NULL CHECK(length(name) BETWEEN 1 AND 120),
 path text NOT NULL CHECK(length(path) BETWEEN 1 AND 1000),
 enabled boolean NOT NULL DEFAULT true,
 UNIQUE(agent_id,path)
);
-- Existing configured destinations become explicitly registered destinations.
INSERT INTO qdt_backup_destination(agent_id,name,path)
 SELECT DISTINCT replica_agent_id,'Backup-Speicher',replica_path FROM qdt_backup_profile
 WHERE replica_agent_id IS NOT NULL AND replica_path<>'' ON CONFLICT DO NOTHING;

CREATE TABLE qdt_backup_access (
 id uuid PRIMARY KEY,
 run_id bigint NOT NULL REFERENCES qdt_backup_run(id) ON DELETE CASCADE,
 agent_id bigint NOT NULL REFERENCES agents_agent(id) ON DELETE CASCADE,
 source text NOT NULL CHECK(source IN ('primary','replica')),
 expires_at timestamptz NOT NULL,
 UNIQUE(run_id,agent_id,source)
);
CREATE INDEX qdt_backup_archive_site ON qdt_backup_profile(site_id,archived_at);

ALTER TABLE qdt_backup_profile ADD COLUMN destination_id bigint REFERENCES qdt_backup_destination(id) ON DELETE RESTRICT;
UPDATE qdt_backup_profile p SET destination_id=d.id FROM qdt_backup_destination d WHERE d.agent_id=p.replica_agent_id AND d.path=p.replica_path;
CREATE OR REPLACE FUNCTION qdt_backup_device_deleted() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 UPDATE qdt_backup_run SET status='canceled',finished_at=now(),error='Quell-Agent wurde gelöscht.' WHERE agent_id=OLD.id AND status IN ('queued','running');
 UPDATE qdt_backup_restore SET status='failed',updated_at=now(),error='Recovery-Agent wurde gelöscht.' WHERE agent_id=OLD.id AND status IN ('queued','running');
 RETURN OLD;
END $$;
CREATE TRIGGER qdt_backup_device_deleted BEFORE DELETE ON agents_agent FOR EACH ROW EXECUTE FUNCTION qdt_backup_device_deleted();

CREATE OR REPLACE FUNCTION qdt_backup_device_moved() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF (SELECT client_id FROM clients_site WHERE id=OLD.site_id) IS DISTINCT FROM (SELECT client_id FROM clients_site WHERE id=NEW.site_id) THEN
  IF EXISTS(SELECT 1 FROM qdt_backup_destination WHERE agent_id=OLD.id) OR EXISTS(SELECT 1 FROM qdt_backup_replica WHERE agent_id=OLD.id) THEN
   RAISE EXCEPTION 'Backup-Ziel kann nicht zu einem anderen Kunden verschoben werden.' USING ERRCODE='23514';
  END IF;
  UPDATE qdt_backup_profile SET agent_id=NULL WHERE agent_id=OLD.id;
  UPDATE qdt_backup_run SET agent_id=NULL,status=CASE WHEN status IN ('queued','running') THEN 'canceled' ELSE status END WHERE agent_id=OLD.id;
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER qdt_backup_device_moved BEFORE UPDATE OF site_id ON agents_agent FOR EACH ROW EXECUTE FUNCTION qdt_backup_device_moved();
