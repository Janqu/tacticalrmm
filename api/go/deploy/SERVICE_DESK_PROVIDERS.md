# Telegram and Twilio WhatsApp

Release: `qdt-service-desk-20261029-providers`. Builds on the verified
`qdt-documentation-history-20261029` release. Configuration is under
`https://rmm.q-dt.de/tickets/settings`, in separate Telegram and Twilio WhatsApp tabs.

Follow-up: `qdt-service-desk-20261029-media-templates` adds channel files and approved
WhatsApp text templates. See [SERVICE_DESK_MEDIA.md](SERVICE_DESK_MEDIA.md) for the
current workflow, file limits and live acceptance.

## Setup

Only administrators can configure channels or assign unassigned messages to a
customer site. Credentials are stored in the existing private server settings
file; GET responses expose only presence flags. Empty credential fields preserve
saved values. Saves use the settings version and retain other channels.

Telegram needs a BotFather token, a random webhook secret of at least 16 allowed
characters, and the public callback
`https://api.q-dt.de/service_desk/channels/telegram/webhook/`. Save and enable the
channel, then explicitly register its webhook using the provided button. Pending
updates are retained. Only private human-to-bot messages are accepted. Changing
the bot requires changing the webhook secret as well.

Twilio needs the Account SID, primary Auth Token, and a provisioned WhatsApp sender
in `whatsapp:+E164` format (or configured Twilio sandbox). Configure
`https://api.q-dt.de/service_desk/channels/twilio/webhook/` as its incoming POST
webhook in Twilio. The exact configured public URL participates in signature
verification. The handler verifies account, sender, recipient and all form fields.

## Ticket workflow and limits

Incoming messages first appear in the provider inbox. Explicit site assignment
creates an internal ticket without granting portal access or sending a message.
Subsequent messages from that provider/account/contact can join the assigned
ticket within 24 hours. Ticket access follows existing site permissions. Replies
are explicit and are isolated by provider/account, with idempotency protection.

Telegram supports private plain-text replies up to 4096 characters. Twilio
supports WhatsApp plain-text replies up to 1600 characters within the 24-hour
service window. Its original message timestamp is retrieved from Twilio so delayed
webhooks do not extend the window. Media is represented by a placeholder; media
transfer, outbound templates, delivery/read callbacks and multiple accounts per
provider are not included. API acceptance does not confirm customer delivery.

## Deployment and verification

The scoped rollout script backs up the service tables, private settings, dedicated
binary and proxy configuration. Migration `062_service_desk_providers.sql` adds a
provider discriminator to the existing message table; legacy messages default to
`meta`. No main RMM or installer binary is replaced. Existing non-service-desk
frontend assets are copied unchanged. A rollback timer remains armed until
authenticated browser acceptance and integrity checks pass. Downgrading to the
previous binary is refused if non-Meta messages exist, because the previous code
cannot isolate those providers. Data is retained on rollback.

Nginx logging is disabled on the new exact webhook locations; Caddy removes the
Telegram secret header and retains existing Meta verification-token redaction.
The rollout checks this with nonsecret log probes. Portal staff-API restrictions
remain in place.

Validation includes race-enabled Go/Postgres tests, provider request and signature
tests, secret redaction, permission boundaries, deduplication, account isolation,
expired Twilio windows, frontend regression tests, production builds, and local
browser flows with mocked providers. Live browser acceptance reads settings only.
Real provider accounts, incoming messages, external registration and delivery
remain unverified until credentials and provider-side webhooks are configured.

Live acceptance completed on 2026-10-29. Server backup marker:
`/var/backups/qdt-service-desk-20261029-providers/VERIFIED`.
All 68 frontend tests and scoped race-enabled backend tests passed. Authenticated
browser checks confirmed both new settings tabs and the existing documentation
versions. Integrity checks confirmed unchanged main API/installer processes,
unrelated frontend assets and private settings; log redaction was verified. Both
new providers remain disabled with no credentials configured.

References: [Telegram Bot API](https://core.telegram.org/bots/api),
[Twilio webhook security](https://www.twilio.com/docs/usage/security),
[Twilio Message resource](https://www.twilio.com/docs/messaging/api/message-resource).
