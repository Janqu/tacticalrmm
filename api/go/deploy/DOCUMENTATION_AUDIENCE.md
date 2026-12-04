# Documentation audience: internal vs. public, per customer, site and device

Apply `migrations/101_documentation_audience.sql` before deploying the API
(the upgrade runner and `compose.yaml` include it). It is idempotent and only
adds:

- `go_service_record.portal_site_ids`, `portal_agent_ids` (jsonb, default `[]`)
- table `go_service_portal_client(client_id, articles_enabled, updated_at)`,
  cascading with the customer

Manual production deployments must grant the API role `SELECT, INSERT, UPDATE`
on `go_service_portal_client` (the default privileges in `999-grants.sql`
cover new tables when the migration runs as the owner). No data is rewritten:
`portal_visible` stays the audience flag and `portal_client_ids` keeps its
customer releases, so existing public articles look exactly as before. Rolling
back the API leaves the new columns unused; the old binary keeps working on
customer releases and ignores site/device releases and the customer switch.

## Model

- **Audience.** `portal_visible=false` is *Intern* (default for new, copied and
  existing articles), `true` is *Öffentlich*. Turning an article public in the
  editor needs an explicit confirmation. Portal text stays plain text.
- **Targets.** A public article is shown if any target matches: the whole
  customer (`portal_client_ids`), the contact's/device's site
  (`portal_site_ids`) or the device (`portal_agent_ids`). The optional software
  name must also match. Internal articles keep their targets for a later
  publication; nothing reads them in the portal.
- **Customer switch.** "Artikel im Portal/Hilfe-App anzeigen" per customer.
  Off hides every article for that customer (list, search, direct read); the
  portal hides its article area (`/me/` returns `articles: false`). No row = on.
- **One predicate.** `portalArticleVisible` in `service_portal_articles.go` is
  used by list, search and detail.

## Device releases

Device targets match only in a QDT Hilfe device session. The device, site and
customer come from the server-side session (`go_service_device_session`,
bound to the agent token), never from request parameters. A normal portal
contact login has no device concept (contacts see all company tickets and are
not linked to devices), so device-only articles are **not** visible there;
contacts see customer releases and releases to their assigned site.

The software condition checks the device itself in a device session and any
device of the customer for a contact login (unchanged).

## Who may change releases

Editor saves and the customer view (Ticket-Einstellungen → Hilfeartikel) write
the same columns and share one check (`articleTargetAllowed`). Both need the
documentation edit right (`can_manage_sites`) plus:

- whole customer and the customer switch: access to **all** sites of the
  customer (before 101, access to one site was enough for a customer release;
  existing releases remain, but such users can no longer add or remove them);
- site: access to that site;
- device: device listing right (`can_list_agents` or `can_edit_agent`) and the
  device within the user's scope.

Only added or removed targets are checked, so a site-scoped editor can still
save an article whose other releases lie outside their scope. Targets whose
customer/site/device was deleted can always be removed. A customer-side change
bumps the article version, so a stale editor copy gets a conflict instead of
restoring old targets. Changes are audited (`service_desk`).

## Acceptance

1. New article: *Intern*, not in portal or Hilfe app.
2. Publish to one site: confirmation appears; contact of that site and devices
   at that site see it; other sites of the customer do not.
3. Release to one device: visible in the Hilfe app on that device only.
4. Switch customer off: portal article area disappears, Hilfe app lists no
   articles, direct links return 404; other customers unaffected.
5. Site-scoped user cannot release to a whole customer with further sites.
