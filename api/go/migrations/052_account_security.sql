-- Run before the new API. Old setup tokens are indistinguishable from sessions.
DO $security$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_attribute
        WHERE attrelid = 'knox_authtoken'::regclass AND attname = 'setup_only' AND NOT attisdropped) THEN
        ALTER TABLE knox_authtoken ADD COLUMN setup_only boolean NOT NULL DEFAULT false;
        -- Deployment records reference installer tokens; retain those credentials.
        DELETE FROM knox_authtoken WHERE user_id IN (
            SELECT id FROM accounts_user WHERE NOT is_installer_user
        );
    END IF;
END
$security$;

ALTER TABLE accounts_apikey ALTER COLUMN key TYPE varchar(80);
UPDATE accounts_apikey SET key = 'sha256:' || encode(sha256(convert_to(key, 'UTF8')), 'hex')
WHERE key NOT LIKE 'sha256:%';
