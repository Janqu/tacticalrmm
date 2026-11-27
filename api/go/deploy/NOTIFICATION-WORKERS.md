# Native notification and policy workers

These files are rollout templates; they have not been installed in production.

Apply migrations `032_sms_delivery_queue.sql`, `033_alert_action_queue.sql`,
`034_policy_sync.sql`, `036_agent_recovery.sql` and `037_agent_removal.sql`
before enabling the corresponding producers/workers. The API starts action,
SMS, agent-recovery and agent-removal workers under its existing shutdown
context only when `QDT_ALERT_ACTIONS_ENABLED=true`,
`QDT_SMS_DELIVERIES_ENABLED=true`, `QDT_AGENT_RECOVERIES_ENABLED=true` or
`QDT_AGENT_REMOVALS_ENABLED=true`. All default to false. Action dispatch,
bulk recovery and durable uninstall require configured NATS transport.
Agent removals also require `NATS_AUTH_CONFIG` (or `NATS_EXTERNAL_PROVISIONER=true`)
so revoked credentials leave the broker promptly. With removals disabled, DELETE
keeps the existing synchronous uninstall path.

Server-script actions also require the existing database setting
`enable_server_scripts=true` and, unlike Django, an explicit
`TRMM_DISABLE_SERVER_SCRIPTS=false` in the API environment: server scripts are
off by default. Any true `HOSTED` or `DEMO` flag still disables them. Invalid nonempty boolean values fail API startup rather
than silently ignoring a restriction. Agent-script actions preserve the
configured Nushell and Deno runtime settings, including an explicitly empty
Deno permission list.

SMTP/Matrix/push retain their existing independent worker switches. SMS reads
Twilio credentials and global recipients from existing core settings, with
alert-template recipient overrides. No additional provider secret file is used.
Claimed actions and ambiguous SMS deliveries are never automatically retried.
Inspect their queue records after an interrupted execution or provider failure.

## Policy synchronization timer

1. Build `./cmd/scheduled-jobs` for the server and place the binary at
   `/opt/rmm-go-trial/scheduled-jobs` (or adjust the supplied service path).
2. Create `/etc/qdt-rmm/api.env` with the same `DATABASE_URL` and
   `DJANGO_CACHE_REDIS_URL` as the API. Keep the file root-owned and mode 0600;
   systemd reads `EnvironmentFile` before changing to the `tactical` service
   account. Use the Django cache database, not the session Redis database.
3. Copy the two `deploy/systemd/qdt-rmm-policy-sync.*` unit files to
   `/etc/systemd/system/`, then run `systemctl daemon-reload` and
   `systemctl enable --now qdt-rmm-policy-sync.timer` during the approved rollout.

The timer executes `scheduled-jobs --job sync-policy-cache` about every 30 seconds
and does not overlap its own invocation. PostgreSQL additionally serializes
concurrent workers with an advisory transaction lock. Enrollment and changes to
client/site/global policies enqueue a generation atomically with their mutation;
failed synchronization leaves it pending. The worker updates inherited alert
bindings and invalidates compatible Django site-policy cache keys while a hybrid
installation still has Python readers. With no Redis URL, Go's direct policy
resolution still works, but hybrid Django caches are not invalidated.

Before activation, `scheduled-jobs --job sync-policy-cache --dry-run` reports
whether a generation is pending without changing data. Check
`journalctl -u qdt-rmm-policy-sync.service` and timer status after activation.
