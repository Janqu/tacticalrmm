# Customer-visible documentation

Apply `migrations/076_documentation_visibility.sql` before deploying the API. The upgrade runner includes it; manual production deployments must grant the API role `SELECT, INSERT, UPDATE` on `go_service_record` as before (the migration only adds columns).

Existing articles remain internal. In Documentation, an editor can enable customer visibility, select the permitted customers, and optionally enter an exact software name from the device inventory. The portal checks customer membership and the reported software on every list, search, and direct article read. A removed customer, revoked release, or missing software immediately removes access. Portal articles are displayed as plain text so internal document comments and embedded media are not exposed.

Superseded in part by `DOCUMENTATION_AUDIENCE.md` (migration 101): site and device targets, the per-customer switch and stricter scope rules for whole-customer releases.
