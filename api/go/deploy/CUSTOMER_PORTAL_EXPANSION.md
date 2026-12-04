# Customer portal and Microsoft 365 setup

Released with registration support as `qdt-customer-portal-20261117` on 2026-11-17.
See `CUSTOMER_PORTAL_REGISTRATION.md` for production acceptance and rollback.

## Portal

- Search ticket titles and descriptions (literal search, including `%` and `_`).
  Filter active, waiting, closed or individual statuses. Counts use the same
  company, portal visibility and search scope as the list.
- Ticket replies appear in chronological order. Changing filters keeps the open
  ticket and reply draft; leaving the ticket protects unsaved text and images.
  Expired sessions clear company data and drafts.
- Customers can attach PNG/JPEG screenshots to their own visible tickets:
  maximum 5 MiB, 16,000 pixels per dimension, 40 million pixels, 20 per ticket.
  Server decoding rejects invalid images. Repeated uploads with the same request
  UUID are idempotent; differing bytes with an existing UUID return a conflict.
- Technicians can view screenshots with their existing service/site permissions.
  Files are authenticated attachments with no-store, nosniff and sandbox headers.

Deployment must include migration `067_service_portal_screenshots.sql`, the
required table/sequence grants for the existing restricted database role, the API routes and the matching portal/technician builds.
Migration 068 from the technician release remains required. The example portal
nginx configuration raises only `/service_desk/portal/tickets/` to `7m` for
base64-encoded image requests; retain the smaller limit on login/session routes.
Do not expose the technician Microsoft setup routes on the portal-only proxy.

## Microsoft 365 dialog

> Superseded 2026-12-04: the automatic setup now uses a browser sign-in against a
> QDT multi-tenant setup app instead of Azure CLI device codes. See
> `M365_BROWSER_SETUP.md`; the Azure CLI notes below are historical.

The technician administration screen opens the existing settings component in a
dialog. Global administrators can register a dedicated single-tenant Entra app
without manually copying tenant IDs, app IDs or secrets. Existing applications
remain configurable through the manual section.

Runtime requirements:

- Azure CLI (`az`) installed on the isolated Service Desk API server and available
  on the service PATH. Use the supported Microsoft installation method for the
  server OS; no runtime package installation occurs through an HTTP request.
- Existing writable `SERVICE_DESK_SETTINGS_DIR`. Credentials retain the existing
  atomic, versioned settings storage (directory 0700, file 0600).
- Exact public HTTPS technician origin in `CORS_ALLOWED_ORIGINS`; consent returns
  to that origin at `/tickets/settings`.
- A Microsoft account permitted to register applications and grant administrator
  consent to Microsoft Graph application permissions `Mail.Read` and `Mail.Send`.
  Microsoft conditional-access policy can disallow device-code sign-in.

Flow: specify mailbox (and optionally a verified tenant domain or tenant ID),
start sign-in, enter the displayed code at Microsoft, grant administrator consent
in Microsoft, then explicitly check and adopt the connection. The backend checks
actual Graph app-role assignments and reads mailbox folder metadata. It neither
imports nor sends mail during setup. The browser never receives the app secret,
Azure tokens or raw CLI output.

**Mail.Read/Mail.Send application consent initially applies tenant-wide.** Restrict
access in Exchange to the intended mailboxes before enabling the mail service.
Adoption saves the new connection with mail disabled and clears the previous
additional-inbox list. The portal URL and other messaging channel settings remain
preserved. A successful connection replaces the saved Microsoft credentials;
existing Entra applications are not deleted or modified.

The generated secret expires after six months and its date appears in the dialog.
Renew the application credential before that date. Automatic renewal is not part
of this change.

Only the initiating administrator can see or act on a setup session. Setup times
out after ten minutes; process and file locks prevent simultaneous registrations.
A separate temporary Azure configuration directory holds the administrative
login and is removed after completion/cancellation. Failed or cancelled setup
attempts delete only the application they just created, when its ID is known.
Cleanup failures return that new app ID for administrator review. After a process
crash or an ambiguous app-creation response, review incomplete Entra registrations
before starting again. Sessions are process-local; do not run this flow behind
multiple instances without sticky routing and a shared setup lock.

API: global-admin-only GET/POST `/service_desk/microsoft/setup/`, POST
`/service_desk/microsoft/setup/:id/apply/` and `:id/cancel/`. GET returns availability
and a sanitized owner-scoped status. Mutation requests use the existing settings
version and rate limiter. If Azure CLI is absent, manual setup remains available.

## Validation

Focused Vue tests cover filtering, stale responses, draft protection, expiration,
screenshot retries, saved-only connection checks and automatic setup transitions.
Go race tests cover registration, role verification, owner isolation, cancellation
(including during checks), stale-settings conflicts, credential expiry and cleanup.
PostgreSQL tests cover company/site isolation and idempotent uploads.

Real Microsoft tenant consent and Exchange scoping require an administrator and
have not been exercised by the local mocks. No real application was registered
and no customer mail was sent during development.

References: Microsoft Azure CLI interactive login, `az ad app create`,
`az ad app credential reset --append`, and Entra admin consent documentation.

Verified locally on 2026-11-17:

- 58 focused frontend tests passed.
- TypeScript validation and all three production builds (portal, isolated Service
  Desk, full RMM) passed. Existing bundle-size/runtime stylesheet warnings remain.
- Service Desk/Graph/screenshot Go tests passed with PostgreSQL and the race
  detector; migration/deployment tests passed.
- Browser mock verified device-code, consent and adoption stages; mail remained
  disabled. The seven changed frontend files were transferred after a baseline
  hash check and match the tested source. The temporary test database was stopped.
- The broad frontend run was not green: a navigation assertion on unchanged
  `MainLayout.vue` failed, and the field-rules test could not access its Vite cache
  and localhost listener inside the sandbox. These files were not changed here.

Local mock previews (while the development server is running):
`http://127.0.0.1:5199/portal-preview.html` and
`http://127.0.0.1:5199/office-preview.html`.
