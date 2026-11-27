CREATE TABLE IF NOT EXISTS go_service_device_session (
 digest varchar(64) PRIMARY KEY,
 agent_id bigint NOT NULL REFERENCES agents_agent(id) ON DELETE CASCADE,
 user_id bigint NOT NULL REFERENCES accounts_user(id) ON DELETE CASCADE,
 site_id bigint NOT NULL REFERENCES clients_site(id) ON DELETE CASCADE,
 client_id bigint NOT NULL REFERENCES clients_client(id) ON DELETE CASCADE,
 agent_token_digest varchar(64) NOT NULL,
 expires_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS go_service_device_session_agent_expiry ON go_service_device_session(agent_id,expires_at);

-- Reassignment, account disablement and credential rotation permanently revoke old grants.
CREATE OR REPLACE FUNCTION revoke_service_device_sessions() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_TABLE_NAME = 'agents_agent' THEN
  DELETE FROM go_service_device_session WHERE agent_id = OLD.id;
 ELSIF TG_TABLE_NAME = 'clients_site' THEN
  DELETE FROM go_service_device_session WHERE site_id = OLD.id;
 ELSIF TG_TABLE_NAME = 'accounts_user' THEN
  DELETE FROM go_service_device_session WHERE user_id = OLD.id;
 ELSE
  DELETE FROM go_service_device_session WHERE user_id = OLD.user_id;
 END IF;
 RETURN NULL;
END;
$$;
DROP TRIGGER IF EXISTS service_device_agent_changed ON agents_agent;
CREATE TRIGGER service_device_agent_changed AFTER UPDATE OF site_id ON agents_agent
 FOR EACH ROW WHEN (OLD.site_id IS DISTINCT FROM NEW.site_id) EXECUTE FUNCTION revoke_service_device_sessions();
DROP TRIGGER IF EXISTS service_device_site_changed ON clients_site;
CREATE TRIGGER service_device_site_changed AFTER UPDATE OF client_id ON clients_site
 FOR EACH ROW WHEN (OLD.client_id IS DISTINCT FROM NEW.client_id) EXECUTE FUNCTION revoke_service_device_sessions();
DROP TRIGGER IF EXISTS service_device_user_changed ON accounts_user;
CREATE TRIGGER service_device_user_changed AFTER UPDATE OF is_active,agent_id ON accounts_user
 FOR EACH ROW WHEN (OLD.is_active IS DISTINCT FROM NEW.is_active OR OLD.agent_id IS DISTINCT FROM NEW.agent_id) EXECUTE FUNCTION revoke_service_device_sessions();
DROP TRIGGER IF EXISTS service_device_token_changed ON authtoken_token;
CREATE TRIGGER service_device_token_changed AFTER DELETE OR UPDATE ON authtoken_token
 FOR EACH ROW EXECUTE FUNCTION revoke_service_device_sessions();
