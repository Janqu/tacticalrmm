# Secrets at rest

## Rollback

Once migrations 150 and 151 are applied and the matching API has started, there are only
two ways back:

1. **Restore a pg_dump taken before the deploy**, together with the old binaries.
2. **Forward-fix only**: keep schema and API, fix the problem in a new release.

An older API binary on the migrated database is **not** a rollback. Reasons:

- **Sealed values (151).** At start the API seals TOTP keys, the SMTP password, Twilio, AI and
  Hetzner tokens, SNMP communities and the RustDesk signing key in place (`qdtsec1:…`). An older
  binary reads that string as the secret itself: every TOTP login fails (users are locked out),
  mail, SMS, AI and SNMP stop. There is no unseal step.
- **Placeholder agent tokens (150).** Tokens issued or rotated after the cutover exist only as
  `key_hash`; `key` holds a `hashed:` placeholder. An older binary authenticates by `key`, so
  those agents can no longer check in or connect to NATS. The plaintext cannot be recovered.

Before the deploy (`deploy/deploy.sh` makes no database backup):

```sh
dump=/var/backups/qdt-rmm-before-150-151-$(date +%Y%m%d%H%M).dump
pg_dump -Fc -d "$DATABASE_URL" -f "$dump"
pg_restore -l "$dump" > /dev/null   # the dump is readable
```

Rollback with that dump: stop every process that uses the database (api, jobs, service-desk,
remote-desktop, dashboard-live, backup-monitor, legacy-reports), restore the dump
(`pg_restore --clean --if-exists -d "$DATABASE_URL" <dump>`), install the old binaries, start.
Everything written since the deploy is lost (tickets, audit, check-ins, settings). Agents that
already rotated their token have a token the restored database does not know and must be
re-enrolled. Therefore keep the rollback window short: roll out the agent build with rotation
support and request rotations only once a rollback is ruled out. Never run the plaintext
cleanup in "Agent tokens" while a rollback is still possible.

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

## Agent tokens (migration 150)

Agent tokens (`authtoken_token`) are looked up by `key_hash` (`sha256:<hex>`, the same scheme as
API keys). NATS uses `nats_password_hash` (bcrypt) and no longer needs the plaintext.

- **New tokens** (enrollment, rotation) are never stored. `key` gets a non-secret `hashed:<random>`
  placeholder.
- **Legacy tokens** keep their plaintext in `key` until the cleanup below. The migration derives
  `key_hash`. The NATS provisioner writes `nats_password_hash` on its first sync. A trigger derives
  `key_hash` for rows that an older API binary still inserts with plaintext.
- **Device sessions** are bound to `key_hash`. They end when the token changes. They do not end
  on bookkeeping updates.
  A device session requested with the old token during the grace window is refused with 409;
  the agent requests it again with its new token.

### Rotation

Every authenticated agent callback answers with `X-QDT-Token-Rotate: 1` in these cases:

- an admin requested rotation;
- the agent version changed since the last rotation;
- the token is older than `QDT_AGENT_TOKEN_ROTATION_DAYS` (default 30; `0` turns off only the
  age rule).

The agent then does three things:

1. It calls `POST /api/v3/token/rotate/` with its current token and receives a new token. The
   new token is stored as pending.
2. It stores the new token locally.
3. It calls `POST /api/v3/token/rotate/confirm/` with the new token. This first use promotes the
   new token. The old token stays valid for 10 minutes. After promotion NATS accepts only the
   new token, and the agent reconnects with it.

A pending token that is never used changes nothing: the old token stays current, and after
10 minutes the agent is asked again. Agents without rotation support ignore the header.

Issue and promotion are written to the audit log (action `agent_token_rotation`, never the
token). A request with the old token after the grace window is rejected (401) and logged as
`agent used its replaced token after the grace window` with the `user_id`: the agent itself
has switched, so the old token was probably copied. Check that agent and rotate it again.

Admin action, for example after the registry ACL fix (superusers only):

```
curl -X POST https://<api>/agents/tokens/rotate/ -H 'X-API-KEY: …' -H 'Content-Type: application/json' -d '{"platform":"windows"}'
```

`platform` is `windows`, `linux`, `darwin` or `all`. Affected agents rotate at their next callback.

### Cutover

1. Apply `migrations/150_agent_token_hashes.sql` **before** deploying the API. Without the
   migration the new API cannot authenticate any agent.
2. Deploy the API. Wait for one NATS provisioning pass (2 s). Then check:
   `SELECT count(*) FROM authtoken_token WHERE key_hash IS NULL OR nats_password_hash IS NULL;`
   The result should be 0, except for users with tokens but no agent (installer users), which
   NATS does not provision.
3. Roll out the agent build with rotation support. Agents rotate after the update. Each rotation
   replaces that agent's plaintext `key` with a placeholder.
4. **Later cleanup**, once every row has a NATS hash. This drops the remaining plaintext.
   It is irreversible for those rows.

   ```sql
   UPDATE authtoken_token SET key = 'hashed:' || replace(gen_random_uuid()::text, '-', '')
    WHERE key NOT LIKE 'hashed:%' AND key_hash IS NOT NULL AND nats_password_hash IS NOT NULL;
   ```

Rollback: an API binary older than migration 150 authenticates by `key` only. Agents whose token
was issued or rotated after the cutover can then no longer sign in until the newer API returns.
Do not run the cleanup until rollback is no longer an option.
