# Remember the complete ticket view

Release `qdt-service-desk-20261029-view-preferences` extends the account-scoped
browser preference to site/customer selection, status, priority, incoming channel,
search, team, tag, sorting and ticket view (open, mine, all, etc.). Selection changes
are saved without storing ticket selections, drafts, messages or credentials.
Restoration happens before the first list request, on page one. Active advanced
filters reopen their controls. This is local to the account and browser, not a
server profile or a cross-device setting.

The versioned view key validates enums, string limits and site ID syntax. A saved
site is restored only if present in the currently permitted sites. Missing or
blocked storage falls back safely. The earlier saved channel is migrated when no
complete view exists. Reset clears all list filters, restores the active view and
removes both complete/legacy channel preferences.

Explicit client/site/agent, ticket and new-ticket links use their requested scope
and clean filters; they neither apply nor overwrite the saved main view. An
explicit view query takes precedence over the remembered view. Reset within a
context link retains its required site and leaves the main preference unchanged.

Validation: 84 frontend tests including first-request restoration, scoped-link
precedence, unavailable sites, malformed data, account isolation and migration;
dedicated build; local browser reload with all nine preferences and navigation to
another RMM site followed by restoration of the main view. The scoped deployment
changes only the ticket frontend and preserves binaries/processes, database,
documentation entry, settings and existing assets. Live acceptance changes only
browser display preferences and creates no tickets or customer messages.

Live acceptance passed on 2026-10-29. Marker:
`/var/backups/qdt-service-desk-20261029-view-preferences/VERIFIED`.
Site/status/priority/channel survived reload and navigation away/back. Complete
reset survived reload. The initial WhatsApp-only preference was restored after
acceptance; all other test selections were cleared. Binary/process/settings and
existing-asset checks passed, with no service restart or database change.
