# Manual agent update route hotfix

Status: deployed and verified on 2026-10-03 after SSH access was restored.

The isolated production API source did not register `POST /agents/update/`.
The earlier literal-route fix only restored `GET /agents/versions/`.
The update dialog also lacked rejection handling.

Changes:
- Restore the POST route with `can_update_agents` permission and tenant scope.
- Use published Windows Inno installers and Unix binaries. The production
  qdt6 manifest includes both Windows installers.
- Restrict requests to the configured published version. Compare numeric
  release and QDT revision; skip current/newer/unrecognized versions.
- Lock the agent while claiming an update and preserve existing pending jobs.
- Preserve ambiguous dispatches, report delivery errors, and return actual
  queued/skipped counts on success.
- Catch UI errors, show an inline alert, and block repeat clicks while waiting.

Source changes are synchronized to `api/go`, `output/qdt-rmm-go`, and the exact
production staging source `ignore/backup-production-20261003/api`. The frontend
fix is in `frontend` and `ignore/backup-production-20261003/web`.

Validation:
- Production-source Go route, permission, tenant isolation, duplicate selection,
  pending-job preservation, Windows/Linux payload, version and failure tests pass
  against the disposable PostgreSQL container.
- Main Go source uses its existing `wolTestDB` fixture; the same tests pass.
- Node regression check verifies rejected promises, double-click prevention,
  busy-state cleanup and queue-count feedback; passes in both frontend trees.
- Production frontend build passes (existing CSS/chunk-size warnings remain).
- `git diff --check` passes.

Prepared release: `ignore/agent-update-20261003/release.tar.gz`.
API SHA256: `051079b7c44cdc186913e29a10b62f16e79cfe11258a62e81d0394e50de587ca`.

`deploy.sh` checks the current API and frontend hashes, saves both prior files,
installs into a new frontend release, retains lazy-loaded assets, and arms a
five-minute rollback timer. `check` uses a short-lived token, deletes it on exit,
checks the existing backup/MDM/read routes, then tests update POST with an empty
selection (200), no authentication (401), and an invalid version (400). It verifies
that the update log count and highest ID did not change. No real device update is
part of this verification. No schema or scheduler changes are needed.

Production verification completed successfully:
- API and frontend deployed; Nginx configuration test and public frontend index
  comparison passed. Previous files retained under `/root/qdt-agent-update-20261003`.
- All eleven authenticated read endpoints returned 200 and rejected anonymous
  access with 401, including backup and MDM endpoints.
- Version list contains one published version and 602 agents.
- Update POST returned 200 for an authenticated empty selection, 401 for anonymous
  access, and 400 for an invalid requested version. No update jobs were added.
- API and Nginx are active; deployment rollback timer was stopped after success.
- Nested Go source regression tests passed as well.
