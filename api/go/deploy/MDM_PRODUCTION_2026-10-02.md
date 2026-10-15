# MDM production rollout — 2026-10-02

The user explicitly selected `rmm.q-dt.de`. The release is live at
https://rmm.q-dt.de, with the API at https://api.q-dt.de.
Verification completed at 2026-10-01 23:24:07 UTC (02 October, 01:24 CEST).

## Release and source

- Go service: `rmm-go-trial`; binary: `/opt/rmm-go-trial/api`.
- API SHA256: `39b42be3c4b61892e04218e5595dd92c070a738877b74f4f5311d6caa1cb5e82`.
- Frontend: `/var/www/rmm/releases/qdt-web-mdm-20261002`.
- API source base: `output/qdt-rmm-go` commit `f86fbed`; frontend base:
  sibling `tacticalrmm-web` commit `bfe7052`, retaining the deployed MainLayout
  scrolling fix. The local Docker checkout is not the production source base.
- Exact isolated sources, source patches, release manifest and deployment scripts:
  `ignore/mdm-production-20261002/`. Unrelated in-progress Backup/Proxmox changes
  were excluded. No source repository commit or push was performed.
- Migrations 023–025 applied atomically under the existing database-owner role.
  Existing service environment, workers, agent routes and credentials preserved.
- Existing hashed frontend assets retained for already-open browser sessions.

## Evidence

- Production database dump: 470957883 bytes, full `pg_restore --file=/dev/null`
  validation succeeded before deployment.
- Go HTTP API/accounts/main tests, MDM PostgreSQL integration tests, Android/FCM
  tests and 11 frontend MDM tests passed on the isolated release.
- Linux amd64 API and frontend production build succeeded; existing CSS/chunk
  warnings remain.
- 26 route checks passed through local nginx and directly against Go; six
  anonymous MDM checks returned HTTP401 through nginx/public HTTPS.
- Public HTTPS index, runtime configuration and entrypoint/MDM bundle hashes
  match the release manifest. Temporary test tokens were deleted.
- Browser session opened the live Mobile Geräte dialog successfully, showing the
  customer/site selectors, empty inventory and missing Android configuration.
- Counts unchanged: 32 customers, 61 sites, 602 agents, 619 users.
- The old smoke script expected a license flag absent in the pre-deployment API.
  Baseline and deployed API both omit it; the updated smoke accepts that existing
  response. All baseline HTTP requests succeeded.

## Backup and rollback

Root-only server directory: `/root/qdt-mdm-20261002/` contains the database dump,
previous binary, nginx/service/environment copies, manifest and verification log.
Manual application rollback: `/root/qdt-mdm-20261002/rollback`.
It restores the prior API and frontend configuration; additive MDM tables remain.
It does not restore an old database over ongoing production writes.
The ten-minute automatic rollback timer was stopped after successful verification.

## Remaining platform setup

Android credentials are not configured, so real Android enrollment is disabled.
Apple enrollment and remote device commands are not implemented. Android/iOS/iPadOS
customer inventory and scoped audit/permissions are available. No device was
registered, changed or remotely wiped during this rollout.
