# Customer self-registration and Microsoft 365 identity

Released on 2026-11-17 as `qdt-customer-portal-20261117`; live acceptance passed.

## Customer flow

The portal offers "Anmelden" and "Neu registrieren". Registration collects an
email address and optional display name. Customers cannot select a company or
site. An explicitly approved, exact email domain determines the company and
default site. Unknown domains and disabled/cross-company contacts receive the
same neutral response and are not registered. Subdomains need separate approval.
Domain normalization supports IDNA. Email tokens last 15 minutes, are stored only
as SHA-256 digests and are redeemed once, by an explicit POST.

No contact or authenticated session is created until email verification succeeds.
Existing enabled contacts within that company retain their original site/name.
Expired links and changed/disabled domain approvals are rejected. Verified
contacts retain the existing company-wide visibility of published tickets.

Microsoft registration starts after entering a corporate address. The approved
domain selects a fixed Microsoft tenant. Authorization code flow uses PKCE,
nonce, one-time server-side state and a Secure/HttpOnly/SameSite=Lax browser
cookie. The existing go-oidc/oauth2 dependencies verify ID-token signature, exact
tenant issuer, audience, expiration and nonce. Only `openid profile email` scopes
are requested. Microsoft email claims never authorize or silently link a contact.

On first Microsoft sign-in, the customer also confirms the entered address via
email **in the same browser**. This prevents someone linking their own identity
to another person's mailbox by sending them an unsolicited verification link.
The immutable tenant ID/object ID pair is then bound to the contact. Later
Microsoft sign-ins use that binding directly. Conflicting bindings cannot be
overwritten by self-registration; the Service Desk must review identity changes.
Linked Microsoft sign-in works with mail transport disabled; first verification
requires mail delivery.

## Technician setup

1. Global administrators open **Portalzugänge → Selbstregistrierung über
   Firmen-Maildomains** and approve a domain and customer/default site. Approve
   only domains exclusively controlled by that customer. Shared public mail
   domains would grant unrelated mailbox owners the same customer access.
2. Optionally set the customer's Microsoft tenant GUID to enable Office 365 for
   that domain. Personal consumer tenants are unsupported. Domain and site
   assignments are immutable through this UI. Disabling/changing approvals is
   versioned and invalidates outstanding registration/authorization flows.
3. Under **Einrichtung → Microsoft 365 für Kundenregistrierung**, configure a
   separate confidential Entra Web application supporting accounts in multiple
   organizational directories. The single-tenant support mailbox app cannot serve
   this purpose. Register the exact Web redirect URI:
   `https://portal.q-dt.de/service_desk/portal/microsoft/callback/`.
4. Save the portal app client ID/secret and enable Microsoft sign-in. Blank
   secrets retain the saved value; clearing credentials while enabled is rejected.
   Secret values are never returned. The existing versioned settings file keeps
   its 0700 directory/0600 file permissions. Mailbox and other channel credentials
   remain independent. Customer tenant consent policies may require approval by
   their Microsoft administrator.
5. Enable the existing mail transport for email verification. The customer login
   app requests no Mail.Read/Mail.Send permissions.

Disabling a domain prevents new self-registrations and Microsoft starts for that
domain. Existing contacts/sessions are retained. To revoke existing access, disable
the contact using Portalzugänge, which deletes its session tokens. Domain approval
changes and completed email verifications enter the existing audit log without
tokens or secrets.

## Database, proxy and API

Deploy migration `069_service_portal_registration.sql` (included in the upgrade
manifest and compose initialization), API and customer/technician frontend builds
together. Earlier migrations, including 055, 067 and 068, remain required. The
restricted database role needs access to the four new `go_service_portal_*`
tables and domain sequence. Staff administration routes must remain inaccessible
through the customer-only proxy.

Public routes, under the existing portal guard and rate limiter:

- GET `/service_desk/portal/registration/`: availability flags only.
- POST the same path: request email verification.
- POST `/service_desk/portal/registration/verify/`: redeem the one-time token.
- POST `/service_desk/portal/microsoft/start/`: get the authorization URL.
- GET `/service_desk/portal/microsoft/callback/`: consume browser-bound state,
  exchange the code and redirect to a fixed portal fragment. Tokens and Microsoft
  error descriptions never enter that fragment.

Global-admin-only GET/POST `/service_desk/registration-domains/` and PUT
`/service_desk/registration-domains/:id/` manage approvals. Updates require an
expected version; the database enforces unique domain-to-company assignments.

All customer POSTs retain the `X-Portal-Request: 1` guard. Email fragments leave
the browser URL before API calls. A deliberate confirmation click prevents link
scanners consuming access automatically. Portal session cookies remain
Secure/HttpOnly/SameSite=Strict, host-only and valid for eight hours.

The nginx example adds an exact Microsoft callback location with URL access
logging disabled (authorization codes) and a longer token verification timeout.
The strict portal CSP/no-referrer policy remains. OIDC states expire after ten
minutes; temporary browser cookies after thirty. Later starts prune expired rows.
Email requests use transaction advisory locks and a per-address one-minute cooldown
alongside the existing IP limiter. No new dependency or password store is needed.

## Validation and limits

Focused Vue tests cover registration payloads, explicit confirmation, fragment
removal, official Microsoft navigation, independent secrets and preserving other
domain drafts. PostgreSQL/race tests cover permissions, exact domain matching,
no contact before proof, reuse/expiry, blocked/cross-company contacts, revocation,
browser-bound linking, identity conflicts, signed ID tokens, tenant/audience/
issuer/nonce, forged signatures and OAuth-state replay/expiry. Existing deployment
tests validate migration manifests and compose mounts.

Real tenant consent and live email delivery require configured Microsoft/mail
applications and have not been exercised against customer systems. No production
settings or domain approvals were created. Local UI mock (while the dev server is
running): `http://127.0.0.1:5200/registration-preview.html`.

Microsoft claim guidance:
https://learn.microsoft.com/en-us/entra/identity-platform/id-token-claims-reference

Verified locally on 2026-11-17: 67 focused frontend tests passed; TypeScript and
all three production builds passed. Service Desk/Graph/screenshot/registration
tests passed with PostgreSQL and the race detector, including the final audit and
company-assignment changes. Migration/deployment tests passed. Browser mock
registration and the 390-pixel mobile layout passed without horizontal overflow.
The six frontend paths in the project match the tested source. The temporary
database was stopped; the local preview remains available while its server runs.

## Production release, 2026-11-17

Portal and technician entry points now use release `qdt-customer-portal-20261117`.
Only `rmm-service-desk.service` was restarted. The binary was built from the last
released source snapshot plus the reviewed portal/settings/Microsoft files.
Migrations 067 and 069 were applied atomically with short lock/statement timeouts;
the existing service database role received only the required table/sequence
permissions. Migration 068 was already present and retained.

Live acceptance compared every new public asset, exercised an authenticated
disabled test-domain creation and stale-version conflict, and repeated the
existing internal time/note/status smoke test. Temporary rows/tokens were removed;
no customer delivery was queued or sent. Anonymous/staff-route isolation passed.
Checksums for 27 protected files, 893 existing RMM files and seven other service
PIDs were unchanged. Old portal files and the previous technician entry remained
unchanged. Browser inspection confirmed the registration entry point publicly.

The rollback timer was disarmed only after `VERIFIED`. Service settings retained
their original contents and 0600 mode. Mail transport remains disabled with no
credentials; portal Microsoft sign-in remains disabled. Production registration
therefore still requires approved customer domains, mail credentials/activation
and the separate portal Entra application described above.

Azure CLI 2.93.0 was installed from the signed Microsoft noble/amd64 repository;
only that package was added. Running it as the tactical service user with an
isolated temporary configuration succeeded. No Microsoft account was signed in.
The CLI installation remains available after an application rollback.

- Binary SHA-256: `ed41f50f484d3c5bbf4c57d71cd4c89727c81f97a60f527943659757d159c477`.
- Release/manifest: `/var/tmp/qdt-customer-portal-20261117/`.
- Backup, service-table dump and acceptance proof:
  `/var/backups/qdt-customer-portal-20261117/`.
- Manual rollback:
  `python3 /var/tmp/qdt-customer-portal-20261117/rollout.py rollback`.

Rollback restores the prior API and both nginx roots while retaining additive
schema, any newly confirmed contacts and current configuration. It does not
restore the database dump or delete customer data.

## Subsequent login UX update (published with qdt-web-20261117)

The next frontend-only change adds a mailbox-check step after accepted link
requests, an address-specific 60-second resend countdown, address correction and
collapsible sign-in help. Responses remain neutral about account existence.
Explicitly unavailable email transport disables requests and explains how to
contact the Service Desk. Existing valid confirmation links can still be redeemed.

Transient failures retain the in-memory confirmation token for retry; an invalid
or expired verification link returns to registration. Secrets still leave the URL
before requests and are never persisted in browser storage. Intentional Microsoft
navigation avoids a redundant unload warning without disabling later draft
protection. No API, database or authentication-method changes are included.

73 focused frontend tests, TypeScript and the portal production build passed.
Browser mocks verified the mailbox-check state and one accepted request; the
390-pixel layout had no horizontal overflow. Tested source was transferred to the
frontend project after a baseline hash check. Preview while the local server runs:
`http://127.0.0.1:5201/registration-preview.html`.

This frontend update was subsequently deployed in `qdt-web-20261117` with the full
RMM frontend refresh. See `AGENT_WEB_RELEASE_2026-11-17.md` for live acceptance,
rollback and the separately pending agent-signing step.
