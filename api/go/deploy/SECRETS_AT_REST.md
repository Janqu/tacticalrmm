# Secrets at rest

## Sealed database fields (migration 151)

These columns are sealed with the attachment keyring (`QDT_ATTACHMENT_KEY`, see
`internal/attachcrypt`), each value bound to `db-field:<table>:<id>:<column>`:

| Table | Column |
|---|---|
| `core_coresettings` | `smtp_host_password`, `twilio_auth_token`, `open_ai_token`, `minimax_token`, `hetzner_token` |
| `accounts_user` | `totp_key` |
| `qdt_snmp_snmpdevice` | `community` |
| `qdt_rustdesk_oidc` | `signing_key` (bytea) |

Stored form: `qdtsec1:<key id>:<wrapped data key>:<object>`. A value copied to another row or
column does not open. Values without the prefix are legacy plaintext; readers accept them.

Behaviour:

- **Write**: always sealed. Without a keyring the write is refused with HTTP 503. There is no
  plaintext fallback. Empty values stay empty.
- **Read**: sealed values are opened; without a keyring the request fails with 503 and a clear
  message. Legacy plaintext is still read until it has been sealed.
- **Existing rows**: the API seals every remaining plaintext value at start
  (`SealLegacySecrets`, one transaction, advisory lock `1363432533/151`, so parallel starts are
  safe). It logs `sealed plaintext database secrets count=N`. Without a keyring it logs a warning
  and changes nothing.

### Cutover

1. Make sure `QDT_ATTACHMENT_KEY` (or `_FILE`) is set for **every** process that reads these
   fields: API, scheduled jobs, service-desk, backup-monitor, legacy-reports. The same key is used
   for device credentials and firewall configs, so production normally already has it.
   Generate a new key only if none exists: `openssl rand -base64 32`. Keep a copy offline and
   **separate from the server backup**: the backup contains the sealed values, not the key.
2. Apply `migrations/151_sealed_secrets.sql` as table owner. It widens the varchar columns to
   `text`, without rewriting the table.
3. Deploy the API and restart it. Check the log line above. Check in SQL:
   `SELECT count(*) FROM accounts_user WHERE totp_key <> '' AND totp_key NOT LIKE 'qdtsec1:%';`
   The result must be 0.
4. Key rotation: set the new key as `QDT_ATTACHMENT_KEY` and move the old one to
   `QDT_ATTACHMENT_OLD_KEYS`. Old values keep opening and new writes use the new key.

Rollback: an older API binary sees `qdtsec1:` strings as the password or token itself, so SMTP,
SMS, AI and TOTP stop working. Roll back only together with a database restore taken before step 3.
