# Ticket channel files and WhatsApp templates

Release: `qdt-service-desk-20261029-media-templates`.

## User workflow

Telegram, Meta WhatsApp and Twilio WhatsApp inbox entries and ticket conversations
show incoming file metadata. Staff can download files or explicitly open JPEG/PNG
previews. The browser uses authenticated blob requests; provider tokens and remote
media identifiers never reach the frontend. Original provider files must still be
available at their first retrieval. Successfully retrieved bytes are cached in
Postgres and included in service-desk database backups.

At a linked ticket, select one file and optionally enter a caption, then send the
reply. Supported formats are JPEG, PNG, PDF, plain UTF-8 TXT, DOCX, XLSX and PPTX.
Images are limited to 5 MiB, all other files to 10 MiB. Type checks inspect bytes,
extension and Office container structure; executable, HTML, SVG and macro files
are excluded. This does not constitute antivirus scanning. Captions are limited
to 1024 characters. Twilio does not support TXT or document captions; send those
messages separately. Twilio does not preserve document filenames at the recipient.

The WhatsApp message-type selector offers provider-approved **text templates**.
Load the catalog, select a language variant, fill every numbered placeholder,
review the preview and attest the contact's WhatsApp consent before sending.
Templates can be sent outside the 24-hour free-text/media window, to an existing
contact linked to that ticket. No arbitrary recipient, bulk messaging or automatic
template sending is added. Template creation/approval remains in Meta WhatsApp
Manager or Twilio Content Template Builder. Media/button/header templates are
excluded. The first 100 provider records are considered; the UI reports more.

Meta requires the WhatsApp Business Account ID in its existing settings and
`whatsapp_business_management` in addition to `whatsapp_business_messaging`.
The catalog validates that the configured sender belongs to that WABA. Twilio
uses its existing Account SID/Auth Token. Approval, account and template variables
are checked again before sending. API acceptance is not a delivery receipt.

## Storage and access

Migration `064_service_desk_media.sql` adds private media references, a request
payload hash and a template reference to the existing message table, plus
`go_service_channel_file` for bounded binary files. It is independent of the
separate `064_documentation_word.sql` migration. Uploads are bound to ticket,
provider, account and actor, then atomically reserved by one outgoing message.
Unsent drafts expire after 24 hours and are cleaned on the actor's next upload;
at most ten pending uploads per actor are allowed. Sent/cache data is retained.

Unassigned inbox media requires admin access. Assigned media requires the ticket's
site access. Downloads send attachment disposition, nosniff, no-store and a
restrictive CSP. The UI previews only validated JPEG/PNG blobs. No raw provider
URL is rendered. Provider downloads use fixed or narrowly allowed trusted hosts,
bounded reads, timeouts and no credential forwarding to Twilio CDN redirects.

Telegram/Meta send multipart uploads directly. Twilio retrieves a cryptographically
random one-hour capability URL scoped to one reserved outgoing attachment; only
its SHA-256 hash is stored. Invalid/expired tokens and failed outgoing messages
cannot download it. GET and HEAD are supported and rate limited. Nginx disables
access logging for that path; Caddy redacts the `media_token` query parameter.

Replies retain request-ID idempotency across text, media and template payloads.
Unconfirmed sends do not automatically repeat. Drafts and uploaded file IDs are
retained on UI failures. Uploads, provider callbacks and send endpoints have
separate bounds and existing authentication/site permissions.

## Deployment and validation

`service_desk_media_rollout.py` backs up the dedicated binary, settings, proxies
and all service tables, validates the package, applies only the media migration
and table/sequence grants, and arms an automatic rollback. It replaces only the
ticket HTML entry and dedicated service binary. Existing main frontend files,
documentation word entry/assets, main API and installer processes are preserved
and hashed. Configuration, schema, log-redaction probes and authenticated browser
acceptance must pass before the rollback timer is stopped. Rollback retains the
additive schema and all stored user data.

Checks cover race-enabled Go/Postgres tests, authenticated file access and hidden
sites, private inbound references and cached downloads, wrong/expired capabilities,
media idempotency, rejected templates, required consent/variables, old service
windows, provider multipart headers and outbound payloads. Frontend tests cover
file draft preservation and template modes. Full frontend build and dedicated
build are checked. Local browser preview and template sending use mocked providers.

The local Chromium file chooser could not upload because the ChatGPT extension's
file-URL permission was absent; that setting was left unchanged. Multipart uploads
and sends are tested at API/component level. Real Telegram/Meta/Twilio delivery,
provider approval and CDN behavior remain unverified until real accounts are
configured. No live provider credentials, settings or customer messages are changed
during deployment acceptance.

Live acceptance passed on 2026-10-29. Marker:
`/var/backups/qdt-service-desk-20261029-media-templates/VERIFIED`.
All 73 frontend tests, scoped race-enabled Go/Postgres tests, full/typechecked
frontend build and dedicated builds passed. Authenticated settings and the
existing documentation were read successfully. Integrity checks preserved the
main APIs, installer, private settings, main frontend and documentation assets.
Actual Caddy probes verified all three query/header secret redactions. No live
credentials, provider registration or customer messages were changed.

Sources: [Telegram Bot API](https://core.telegram.org/bots/api),
[Twilio WhatsApp media](https://www.twilio.com/docs/whatsapp/guidance-whatsapp-media-messages),
[Twilio Content API](https://www.twilio.com/docs/content/content-api-resources),
[Meta's official WhatsApp collection](https://www.postman.com/meta/whatsapp-business-platform/folder/o48mro7/messages).
