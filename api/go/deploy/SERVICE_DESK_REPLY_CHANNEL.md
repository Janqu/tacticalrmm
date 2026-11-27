# Automatic ticket reply channel

Release: `qdt-service-desk-20261029-auto-reply`.

The ticket workspace presents one customer reply composer. The backend determines
the channel from the most recent assigned incoming Telegram, Meta WhatsApp, Twilio
WhatsApp, email or explicitly sourced portal message. Incoming provider time is
used for mail/messengers. Staff notes and outgoing replies do not change routing.
Existing tickets without incoming channel records use their portal assignment;
otherwise they remain internal. Historical portal comments have no reliable
provenance and are not guessed from their author's email address. New portal and
email comments have explicit `source` metadata.

`GET /service_desk/tickets/:id/reply-channel/` returns a scoped route with label,
recipient, original mailbox, readiness/reason and an opaque routing fingerprint.
`POST /service_desk/tickets/:id/reply/` requires that fingerprint plus a request ID.
Messenger replies delegate to the existing protected media/template-aware send
path. The fingerprint is rechecked while holding the ticket lock and immediately
before the provider send. Changes of provider, account, recipient or portal
company fail closed. Additional messages in the same conversation keep the route
stable. A disabled account never causes a fallback to another provider/mailbox.
WhatsApp's existing service window and approved-template rules still apply.

Email responses are queued against the exact imported source message, recipient
and original support mailbox. The worker verifies these associations and selects
the matching configured Graph client. It never substitutes the primary inbox.
This works for manually triaged unknown senders without creating a portal contact
or granting portal access. Existing legacy email notifications also use their
record's original sender mailbox where one is known. Failed and cancelled routed
mail is visible in the admin delivery overview. API/provider acceptance does not
prove recipient delivery; ambiguous sends are not automatically replayed.

Portal replies create public comments and do not additionally queue email.
Internal notes remain separate and private. Earlier messenger histories can be
expanded read-only; they do not offer competing reply fields. Route refresh is
blocked while a reply draft exists, preventing silent draft/provider changes.
On a routing conflict the draft remains available to save/copy before refreshing.

Migration `065_service_desk_reply_channel.sql` adds comment source metadata and
the `go_service_channel_reply` queue/idempotency table. Only the dedicated service
binary, ticket entry and migration/grants are deployed. Main RMM and installer
binaries, existing assets, documentation entry and private settings are preserved.
The rollout backs up all service tables and arms a rollback timer. Rollback retains
the additive schema and queued records; the prior worker ignores the new queue
until this feature is restored.

Validation: scoped race-enabled Go/Postgres tests, 76 frontend tests, full frontend
build/typecheck, dedicated build and Go vet. Tests cover latest-source selection,
stable same-contact routes, stale channel rejection, disabled channels, scoped
access, deduplication, original Graph inbox and portal replies without extra mail.
Local browser acceptance uses mocked Telegram and email routing; no live customer
messages or settings are changed. Real provider/mail delivery remains unverified
until accounts are configured.

Live acceptance passed on 2026-10-29. Marker:
`/var/backups/qdt-service-desk-20261029-auto-reply/VERIFIED`.
Authenticated ticket and documentation pages loaded without console errors.
Production currently contained no tickets, so channel-specific composition was
exercised with local fixtures and isolated Postgres tests; no production fixture
or customer message was created. Main processes/assets, documentation and private
settings passed integrity checks, as did access restrictions and log redaction.
