-- Agent tokens (DRF authtoken_token) are looked up by hash; new tokens are never stored.
-- key_hash = HashAPIKey(token) = 'sha256:'||hex(sha256(token)), as for API keys.
-- nats_password_hash = bcrypt of the token for the NATS authorization file, so the
-- provisioner no longer needs the plaintext. key keeps legacy plaintext until the cleanup in
-- deploy/SECRETS_AT_REST.md; new and rotated tokens store a non-secret 'hashed:' placeholder.
-- Rotation: pending_* holds a handed-out token until its first use; previous_* keeps the
-- old token valid for a grace window. rotation_required is the admin "rotate at next
-- callback" flag; rotated_version is the agent version of the last rotation.
-- Additive and idempotent. Run as table owner; apply BEFORE deploying the matching API.
-- Grants: table-level privileges of the app role cover the new columns.
-- Django foreign keys are DEFERRABLE INITIALLY DEFERRED: the backfill UPDATE below would
-- leave pending trigger events, and CREATE INDEX then fails inside the same transaction.
SET CONSTRAINTS ALL IMMEDIATE;

ALTER TABLE authtoken_token
 ADD COLUMN IF NOT EXISTS key_hash text,
 ADD COLUMN IF NOT EXISTS nats_password_hash text,
 ADD COLUMN IF NOT EXISTS pending_key_hash text,
 ADD COLUMN IF NOT EXISTS pending_nats_password_hash text,
 ADD COLUMN IF NOT EXISTS pending_created timestamptz,
 ADD COLUMN IF NOT EXISTS previous_key_hash text,
 ADD COLUMN IF NOT EXISTS previous_valid_until timestamptz,
 ADD COLUMN IF NOT EXISTS rotation_required boolean NOT NULL DEFAULT false,
 ADD COLUMN IF NOT EXISTS rotated_version text;

-- Device sessions are bound to the token: end them when the token changes, not on every
-- bookkeeping update (backfill, NATS hash, pending rotation).
DROP TRIGGER IF EXISTS service_device_token_changed ON authtoken_token;
DROP TRIGGER IF EXISTS service_device_token_deleted ON authtoken_token;

UPDATE authtoken_token SET key_hash = 'sha256:' || encode(sha256(convert_to(key, 'UTF8')), 'hex')
 WHERE key_hash IS NULL AND key NOT LIKE 'hashed:%';
UPDATE authtoken_token t SET rotated_version = a.version
 FROM accounts_user u JOIN agents_agent a ON a.id = u.agent_id
 WHERE u.id = t.user_id AND t.rotated_version IS NULL;

CREATE UNIQUE INDEX IF NOT EXISTS authtoken_token_key_hash ON authtoken_token (key_hash);
CREATE UNIQUE INDEX IF NOT EXISTS authtoken_token_pending_key_hash ON authtoken_token (pending_key_hash);
CREATE INDEX IF NOT EXISTS authtoken_token_previous_key_hash ON authtoken_token (previous_key_hash);

-- Older API binaries (rollback, parallel deploy) still insert plaintext keys: derive the hash.
CREATE OR REPLACE FUNCTION authtoken_token_key_hash() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.key NOT LIKE 'hashed:%' THEN
  NEW.key_hash := 'sha256:' || encode(sha256(convert_to(NEW.key, 'UTF8')), 'hex');
 END IF;
 RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS authtoken_token_key_hash ON authtoken_token;
CREATE TRIGGER authtoken_token_key_hash BEFORE INSERT OR UPDATE OF key ON authtoken_token
 FOR EACH ROW EXECUTE FUNCTION authtoken_token_key_hash();

CREATE TRIGGER service_device_token_deleted AFTER DELETE ON authtoken_token
 FOR EACH ROW EXECUTE FUNCTION revoke_service_device_sessions();
CREATE TRIGGER service_device_token_changed AFTER UPDATE OF key_hash ON authtoken_token
 FOR EACH ROW WHEN (OLD.key_hash IS NOT NULL AND OLD.key_hash IS DISTINCT FROM NEW.key_hash)
 EXECUTE FUNCTION revoke_service_device_sessions();

