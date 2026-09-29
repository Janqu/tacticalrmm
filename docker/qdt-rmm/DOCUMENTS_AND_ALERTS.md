# Documents and Matrix alerts

Both features are native Go. Production has not been changed.

## Encrypted inventory documents

The API supports attachment list/upload/download/delete with the existing
Fernet-encrypted PostgreSQL rows. Name and content remain encrypted. The original
key is required to read existing documents; never replace it with a newly
generated key. Back up the key separately from the database.

Set `QDT_INVENTORY_ATTACHMENT_KEY_SOURCE` to the existing key file, then use:

```sh
docker compose -f compose.yaml -f docker/qdt-rmm/compose.attachments.yaml up -d api
```

The mount is read-only. Set ownership/group permissions so the image's `qdt-rmm`
user can read it (check with `docker compose exec api id`), without making it
world-readable. In a non-Docker deployment set
`QDT_INVENTORY_ATTACHMENT_KEY_FILE` to the readable key file directly.
Missing, invalid or mismatched keys fail closed with HTTP503. No key is generated
or replaced automatically.

Limits: 10 MiB per file, 50 files per asset. Only the attachment route accepts
an 11 MiB multipart envelope; other requests retain 4 MiB. Multipart parsing is
in memory; Nginx request and response buffering are disabled for attachments.
Downloads use attachment disposition, `no-store` and `nosniff`.

## Matrix delivery (disabled by default)

Apply `api/go/migrations/004_matrix_delivery_queue.sql` to an existing database
before enabling. Fresh Docker databases apply it during initialization. With a
separate database owner, also grant the API role access to the new table.

Only set `QDT_MATRIX_DELIVERIES_ENABLED=true` after reviewing the enabled channel
destinations, bot tokens and agent/template assignments. Keep it false in test
environments with production credentials. Manual test-message requests are
separate and require both core-settings and global-keystore permissions.

Check/task alert transitions enqueue atomically. No historical-alert scan or
Python-delivery backlog is adopted. Matrix transaction IDs remain stable across
retries. Each worker attempts one delivery every five seconds, capped at five
attempts. Native pending messages expire after ten minutes with an explicit
failure instead of sending stale notifications after downtime. Recovery waits
for its failure notification. Disabled channels, changed destinations, revoked
assignments, snoozed alerts and maintenance suppress delivery. Encrypted rooms
are rejected rather than receiving plaintext.

SMTP, SMS, webhook/script actions, SNMP-generated alerts and report delivery are
not covered by this worker. The local tests use HTTPS mocks, not real channels.
