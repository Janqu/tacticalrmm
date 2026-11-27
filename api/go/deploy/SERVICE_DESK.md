# Tickets and documentation

Portal und Einstellungsverwaltung sind seit 29.10.2026 produktiv:
[Kundenportal, E-Mail-Eingang und Live-Rollout](SERVICE_DESK_PORTAL.md).
Der Microsoft-Maildienst bleibt bis zur Einrichtung deaktiviert. Die folgenden
Produktionsnotizen dokumentieren den vorherigen Ausgangsstand.

Ticket-Workflow und dedizierte Ticketoberfläche sind produktiv; neue RMM-Register
bleiben für einen eigenen Release vorbereitet: [Workflow-Erweiterung und Release-Status](SERVICE_DESK_WORKFLOW.md).

Routes: `/tickets` and `/documentation`, available from Verwaltung.
API: `/service_desk/tickets/`, `/service_desk/articles/`, `/<id>/` and ticket `/<id>/comments/`.

RMM-Register, Gerätevorbelegung und Direktlinks: [Integrationsstand](SERVICE_DESK_RMM_INTEGRATION.md).

Bedienungsüberarbeitung nach Zendesk-Vorbild: [UI-Abnahme](SERVICE_DESK_USABILITY.md).

Produktiver Funktions- und Rolloutstand: [Antwortvorlagen und Ticketbearbeitung](SERVICE_DESK_TEMPLATES.md).

## Access
Read requires can_list_sites or can_manage_sites. Create, update and comment require can_manage_sites. Installer and agent accounts are rejected. Customer/site role restrictions apply to list, detail, update and comments. Each record belongs to a site; customer is derived from that site. Site cannot be changed after creation. Device selection requires can_list_agents or can_edit_agent and the device must belong to the chosen site. No new role permissions are implicitly granted.

Updates require expected_version; stale versions return 409. Comments increment the ticket version. Audit entries record actor, record ID, kind and version/comment ID without duplicating article or comment bodies.

## Release
Apply `api/go/migrations/051_service_desk.sql` before releasing the API and frontend. Included in upgrade-database and fresh Compose initialization. For deployments using a separate migration owner, grant the API role SELECT, INSERT, UPDATE on go_service_record/go_service_comment and USAGE, SELECT on their sequences. No worker or scheduler changes are required for this feature.

Use an isolated release containing only the service-desk changes. The current shared checkout contains unrelated API, worker and frontend changes and must not be deployed wholesale. Keep the previous API/frontend binaries for rollback. The additive tables may remain on rollback; do not drop user content.

## Verification
`TRMM_SERVICE_DESK_TEST_DSN=<disposable PostgreSQL DSN> go test ./internal/httpapi -run '^TestService' -count=1`
`node --test tests/serviceDesk.test.mjs tests/ui-controls.test.mjs`
`npm run build`

Initial scope: plain-text articles with category search; tickets with description, status, priority, optional agent and newest 200 comments. Lists paginate at 50. No attachments, outbound email, customer portal, assignments, rich text or deletion in this version.

## Production release r32 — 2026-10-27

Deployed migration 051 to tacticalrmm. API role cetvwjar has SELECT/INSERT/UPDATE on the two new tables and USAGE/SELECT on their sequences. Authenticated public reads, CORS preflight and anonymous 401 responses passed. INSERT/comment/UPDATE/article writes under the actual API DB role passed in a rolled-back transaction; no verification records remain. Browser navigation and article editor loaded with the existing jqueisser session.

Isolation:
- `cmd/service-desk` / `httpapi.NewServiceDesk` starts only service-desk routes and health; no workers or other API routes.
- systemd `rmm-service-desk.service`, executable `/opt/rmm-go-trial/service-desk-api`, loopback `127.0.0.1:18085`.
- nginx routes only `/service_desk/` on api.q-dt.de to the dedicated service.
- Frontend release `/var/www/rmm/releases/qdt-web-service-desk-20261027-r32` copies r31. Only existing `hIOSTmBQ.js` changed (two menu entries); new `service-desk/` assets added. `/tickets` and `/documentation` serve the dedicated entry.
- Frontend dedicated build: `vite build --config vite.service-desk.config.mjs`; source entry `service-desk/main.js` reuses the existing auth store. This release references the preserved r31 stylesheet `gOxamVmi.css`. When replacing the base release, rebuild/adjust that reference or retire the dedicated locations in favor of the integrated application routes.
- Primary API SHA256 remains `edf7b09fb9bfd1ff52aa0ec48e89ecdb543d01fa3a5478bd5e39b110690a71a9`; neither primary API nor installer API was restarted.
- Artifacts and manifest: `/var/tmp/qdt-service-release-r32/`. Backup: `/var/backups/qdt-service-desk-r32/` (previous nginx configs, schema dump, state).
- Rollback: `/var/backups/qdt-service-desk-r32/rollback.sh` restores previous proxy/frontend and stops the service-desk service. Tables/content remain intact. Automatic rollback timer was cancelled only after all public checks passed.

Persistent production UI writes and mobile rendering were not exercised. API write behavior was integration-tested on isolated PostgreSQL before release.

## Production UI acceptance — 2026-10-27, follow-up

Tested through the deployed UI using the existing signed-in jqueisser session, scoped to #Test-QDT / Clients:
- Created ticket #3, `[UI-Test r32] Ticket speichern und Mobilansicht`; saved a comment, changed status to closed and priority to low. Full page reload and re-opening preserved description, special characters and comment.
- Created `[UI-Test r32] Dokumentation speichern und Mobilansicht`; edited body and category to `UI-Abnahme erfolgreich`. Full reload and re-opening preserved text, paragraphs, category and special characters.
- Native text rendering preserved `ä ö ü ß @ \ € <Test> &` without interpreting markup.
- Chrome viewport testing at 320, 390 and 768 CSS px: document scrollWidth equalled viewport width for both views. Long titles and unbroken strings wrapped within their cards. At 320 px, all editor inputs/selects/textareas and footer actions fit within the viewport; saving from both editors succeeded.
- No browser console errors observed. Temporary viewport override reset.
- Test entries remain clearly labelled under #Test-QDT; ticket #3 is closed. No customer operational records were edited.

Evidence: `/tmp/qdt-ticket-mobile-proof.png`, `/tmp/qdt-ticket-mobile-full-390.png`, `/tmp/qdt-documentation-mobile-full-390.png` on the operator workstation.
Limit: responsive Chrome viewports, not physical iOS/Android devices or their software keyboards.

Cleanup: At the user’s explicit request, test ticket #3 and test article #4 under #Test-QDT / Clients were deleted after checking IDs, titles, author and customer/site. The single test comment was removed by the foreign-key cascade. Database checks confirmed zero remaining records/comments for these IDs. Existing audit history was retained.
