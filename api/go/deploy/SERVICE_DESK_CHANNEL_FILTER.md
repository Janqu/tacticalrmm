# Ticket incoming-channel filter

Release: `qdt-service-desk-20261029-channel-filter`.

The ticket search bar has a visible Eingangskanal selector: all, email, WhatsApp
(Meta and Twilio combined), Meta only, Twilio only, Telegram, portal and internal.
Selection immediately reloads page one, combines with other filters/views and is
cleared by the existing filter-reset control.

`GET /service_desk/tickets/?channel=email` applies the filter server-side before
view counts and pagination. `channel=whatsapp` covers `meta` and `twilio`; specific
provider values remain available. Unknown values return 400. Incoming source
ordering and portal/internal fallback match list icons and automatic reply
routing. A historical channel does not match when another channel has a newer
customer message. Staff notes/outgoing replies do not change the channel.
Existing customer/site scopes remain on the filtered query. No schema changes.

Validation: scoped race-enabled Go/Postgres tests (including both WhatsApp
providers, latest email vs historical Telegram, counts, page two, invalid input
and restricted sites), 77 frontend tests, dedicated builds, local browser filters
and read-only live acceptance. Local screenshots use labelled example data;
production has no tickets and receives no fixture records or customer messages.
The scoped rollout preserves main RMM/installer processes, existing unrelated
assets, documentation and private settings, with backup and rollback protection.

Live acceptance passed on 2026-10-29. Marker:
`/var/backups/qdt-service-desk-20261029-channel-filter/VERIFIED`.
The release preserves the newer verified documentation compatibility update.
Authenticated filter selection and documentation loaded without console errors;
integrity and access checks passed. Production has no tickets, so populated
results were verified with local fixtures and isolated PostgreSQL tests.
