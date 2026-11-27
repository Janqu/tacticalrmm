# MCP permissions and UI deployment — 2026-10-19

Deployed to `rmm.q-dt.de` / `api.q-dt.de` as release r15.

- API: `/opt/rmm-go-trial/api`, SHA-256 `80d79909b2e731df10154cafe8bd20a08c2fc4b14e8b96c6dd445b58241eba12`.
- Frontend: `/var/www/rmm/releases/qdt-web-mcp-20261019-r15`, index SHA-256 `13b5dd3b973715aa3a7a66d138ab7006350b384414050e0869a66eb990d29799`.
- Migration `045_mcp_permissions.sql` applied atomically with lock/statement timeouts. All four flags remain false on ordinary roles; no user/key permissions were granted. Existing superuser semantics remain.
- Included the shared Apple-style UI changes and MCP role controls from this session.
- Built from the preceding production source snapshot with targeted changes, excluding unrelated local changes (including the separate backup-restore permission work).

Source and checksummed artifacts: `/var/tmp/qdt-mcp-20261019-r15/source.tar.gz` and `/tmp/qdt-mcp-deploy-20261019` locally.
Rollback: `/var/backups/qdt-mcp-20261019-r15/rollback.sh`; prior binary, nginx configuration and role-table dump retained there. Additive columns remain on rollback. Automatic rollback timer stopped after verification.

Verified: isolated-release MCP/account tests, frontend production build, API health, nginx configuration, active API/nginx/Caddy, public HTML matching the release, anonymous MCP denial, authenticated role API exposing all four boolean fields, superuser MCP discovery, and HTTP 403 for an existing ordinary API key without MCP access. Existing keys were used only locally and never printed or changed. No commands/scripts were executed on customer devices as part of verification. Interactive authenticated UI verification remains outstanding.
