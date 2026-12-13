-- Database secrets sealed with the attachment keyring (internal/attachcrypt SealField,
-- QDT_ATTACHMENT_KEY), bound to "db-field:<table>:<id>:<column>". Sealed values are
-- "qdtsec1:..." and longer than the plaintext, so the varchar limits become text
-- (binary-compatible in PostgreSQL: no table rewrite). Input validation keeps the old limits.
-- Existing plaintext is sealed by the API at start (SealLegacySecrets, advisory lock
-- 1363432533/151); readers accept plaintext until then. qdt_rustdesk_oidc.signing_key is
-- bytea and needs no change. Additive and idempotent; run as table owner.
ALTER TABLE core_coresettings
 ALTER COLUMN open_ai_token TYPE text,
 ALTER COLUMN minimax_token TYPE text,
 ALTER COLUMN hetzner_token TYPE text,
 ALTER COLUMN twilio_auth_token TYPE text,
 ALTER COLUMN smtp_host_password TYPE text;
ALTER TABLE accounts_user ALTER COLUMN totp_key TYPE text;
ALTER TABLE qdt_snmp_snmpdevice ALTER COLUMN community TYPE text;
