# Android setup wizard rollout — 2026-10-02

Live at https://rmm.q-dt.de under **Mobile Geräte → Android einrichten**.
Production verification completed at 2026-10-02 00:01:59 UTC.

- API SHA256: `fccb74cb6873c12244ee5dd3c660bd6622fb601b2e35a0c79baa9aab1bbdcb49`.
- Frontend: `/var/www/rmm/releases/qdt-web-mdm-setup-20261002`.
- Exact isolated API/frontend sources, manifest, release and deployment scripts:
  `ignore/mdm-setup-production-20261002/`. Based on the preceding MDM release;
  unrelated Backup/Proxmox work was excluded. No database migration was needed.
- Service `rmm-go-trial` now has
  `QDT_MDM_SETTINGS_DIR=/var/lib/qdt-rmm/mdm`. The directory is owned by `tactical`
  with mode 0700; uploaded `android.json` is created with mode 0600.
- Administrators can upload and validate the initial Google service-account JSON,
  select an existing enterprise and policy for a customer, then prepare a device.
  Existing credentials cannot be overwritten through this wizard.

## Verification

Go HTTP API/accounts/main tests, setup race tests, 15 frontend MDM tests and
changed-file ESLint passed. Linux amd64 and production frontend builds succeeded.
Production smoke checks passed for 28 authenticated route requests and 12
anonymous access rejections. Public frontend asset hashes match the manifest.
Temporary verification tokens were deleted; API and nginx are active.
Counts remained 32 customers, 61 sites, 602 agents and 619 users.
The live browser displayed the three setup steps, JSON picker, preparation link
and disabled save button until a file is selected.

## Rollback

Backups and verification record: `/root/qdt-mdm-setup-20261002/`.
Manual application rollback: `/root/qdt-mdm-setup-20261002/rollback`.
It restores the previous API, frontend configuration and service environment;
it does not restore the database or delete uploaded credentials.
The automatic rollback timer was stopped after successful verification.

The first activation failed because the server's restrictive umask left the new
parent directory inaccessible to the service user. Immediate rollback restored
the previous version. The parent directory permissions were corrected, service
user access checked, and the second activation passed all verification.

Google credentials have not been supplied: real Google connectivity, enterprise
selection and hardware enrollment remain unverified in production. Existing
Google enterprises/policies and API access are still prerequisites. Apple
enrollment remains unavailable; Apple device inventory remains available.
