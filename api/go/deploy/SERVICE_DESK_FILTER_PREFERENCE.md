# Remember ticket incoming channel

Release `qdt-service-desk-20261029-filter-preference` is frontend only. The
workspace saves explicit channel changes in localStorage under a versioned key
scoped to the authenticated username. It restores the validated enum before the
first ticket-list request, including navigation back into the workspace or a
page reload. No recipients, ticket contents, tokens or other filters are stored.
The existing account name scopes the preference to that account and browser.

Selecting all channels or resetting filters removes the saved preference. Route
initialisation and article navigation never overwrite it. Authenticated-account
changes reinitialise from that account's key. Missing, invalid or inaccessible
browser storage falls back to all channels without blocking normal filtering.
This preference does not require or grant any backend permissions.

Validation: 80 frontend tests, including account isolation/reset/blocked storage,
dedicated build and local browser reload/reset acceptance. The frontend-only
rollout copies existing assets unchanged, preserves the documentation entry and
all binaries/settings, verifies service PIDs and uses a rollback timer. Live
acceptance changes only the explicitly requested browser preference; no customer
messages, tickets, server settings or database records are changed.

Live acceptance passed on 2026-10-29. Marker:
`/var/backups/qdt-service-desk-20261029-filter-preference/VERIFIED`.
WhatsApp selection survived reload and navigation away/back; reset survived reload
as all channels. The newer documentation review release was preserved. Binary,
process, settings and existing asset hashes passed; no service was restarted.
