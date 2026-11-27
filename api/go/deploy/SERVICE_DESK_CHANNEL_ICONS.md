# Ticket list incoming channels

Release `qdt-service-desk-20261029-channel-icons` adds `incoming_channel` to scoped
ticket-list results. It is calculated in one batched query for the visible page
and follows the same incoming timestamps and deterministic ordering as automatic
reply routing. Outgoing messages and staff notes do not change the channel.
Recipients and provider account identifiers are not included in list metadata.
Portal assignments provide the existing fallback; other tickets display Intern.

The existing ticket row shows an icon and text: envelope/E-Mail,
paper plane/Telegram, speech bubble/WhatsApp or WhatsApp · Twilio,
globe/Kundenportal, note/Intern. Text remains visible for accessibility and a
tooltip describes the last incoming channel. No dependency or schema change.

Verification includes the scoped race-enabled Go/Postgres suite (list/route
agreement and staff-note exclusion), 76 frontend regression tests, dedicated
frontend/Linux builds and a local browser overview of all six states. Production
currently has no tickets, so the icon examples are local fixtures; no production
test records or customer messages are created. The scoped rollout preserves the
main RMM/installer, documentation entry, existing assets and private settings,
and uses the usual backup, integrity checks and rollback timer.

Live acceptance passed on 2026-10-29. Backup marker:
`/var/backups/qdt-service-desk-20261029-channel-icons/VERIFIED`.
The authenticated ticket page loaded without console errors; scoped assets,
settings, main processes and documentation passed integrity checks. No migration
or production ticket creation was performed.
