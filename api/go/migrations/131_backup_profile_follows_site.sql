-- A device moved to another site of the same client takes its backup profiles along.
-- Before, they stayed on the old site: its users kept control, the new site's users saw nothing.
-- A move to another client still detaches the profiles, as in 018.
CREATE OR REPLACE FUNCTION qdt_backup_device_moved() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF (SELECT client_id FROM clients_site WHERE id=OLD.site_id) IS DISTINCT FROM (SELECT client_id FROM clients_site WHERE id=NEW.site_id) THEN
  IF EXISTS(SELECT 1 FROM qdt_backup_destination WHERE agent_id=OLD.id) OR EXISTS(SELECT 1 FROM qdt_backup_replica WHERE agent_id=OLD.id) THEN
   RAISE EXCEPTION 'Backup-Ziel kann nicht zu einem anderen Kunden verschoben werden.' USING ERRCODE='23514';
  END IF;
  UPDATE qdt_backup_profile SET agent_id=NULL WHERE agent_id=OLD.id;
  UPDATE qdt_backup_run SET agent_id=NULL,status=CASE WHEN status IN ('queued','running') THEN 'canceled' ELSE status END WHERE agent_id=OLD.id;
 ELSIF OLD.site_id IS DISTINCT FROM NEW.site_id THEN
  UPDATE qdt_backup_profile SET site_id=NEW.site_id WHERE agent_id=OLD.id;
 END IF;
 RETURN NEW;
END $$;

-- Profiles left behind by earlier moves inside one client.
UPDATE qdt_backup_profile p SET site_id=a.site_id
  FROM agents_agent a, clients_site old_site, clients_site new_site
 WHERE a.id=p.agent_id AND p.site_id<>a.site_id
   AND old_site.id=p.site_id AND new_site.id=a.site_id AND old_site.client_id=new_site.client_id;
