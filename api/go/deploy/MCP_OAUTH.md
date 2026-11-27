# MCP OAuth

Published 2026-10-19 with frontend `qdt-web-oauth-20261019-r16` and agent qdt14.

MCP endpoint: `https://mcp.q-dt.de/mcp`. Production MCP and its OAuth endpoints
accept connections only from the public source IP `37.24.64.65`. Select OAuth in
the client and leave the `X-API-KEY` header empty. Public OAuth clients use dynamic registration,
authorization code + mandatory S256 PKCE, and `token_endpoint_auth_method=none`.
Both authorization and token requests must send resource
`https://mcp.q-dt.de/mcp`; the supported scope is `mcp`.

Discovery: `/.well-known/oauth-protected-resource/mcp` and
`/.well-known/oauth-authorization-server`. Unauthenticated MCP requests return
401 with the protected resource metadata in `WWW-Authenticate` when sent from
the allowed IP. Other sources receive 403 for the site, including OAuth and setup.

## Easy Setup

From the internet connection whose public IP is `37.24.64.65`, run with Claude
Code or Codex CLI installed:

```sh
curl -fS https://mcp.q-dt.de/mcp/setup.sh -o mcp-easy-setup.sh
sh mcp-easy-setup.sh claude  # or: sh mcp-easy-setup.sh codex
```

The script checks access to the MCP URL, adds the MCP entry `qdt-rmm-mcp` to the
selected CLI and starts OAuth. Sign in with the RMM account
that has the **MCP verwenden** role permission. This setup uses a local CLI so
requests originate from the allowed connection.

The A record for the MCP host is `142.132.165.65`. The Caddy site in
`mcp-access.caddy` checks the direct peer address before forwarding TLS
requests. `rmm-mcp-ipv6` listens
on loopback port 18090 with `QDT_MCP_PUBLIC_URL=https://mcp.q-dt.de` and background
workers disabled. The setup script is served from `/var/www/rmm/mcp-ipv6/setup.sh`.
Retired MCP paths on the general RMM hosts return 410. The dedicated `wg-mcp` tunnel and
its DNS service were retired when source IP access was enabled.

The browser uses the existing dashboard login (including configured MFA/SSO),
then shows the client's declared name, exact registered callback, user and rights.
Consent is explicit and bound to that logged-in user. Manage/revoke connections
at `https://mcp.q-dt.de/mcp/authorize`. Access tokens expire after ten minutes;
refresh tokens rotate and the connection expires after thirty days. Reusing a
consumed refresh token revokes the entire family. Codes are single-use and expire
after one minute. Only token hashes are stored. Expired families are removed when
a new authorization request is created.

OAuth does not broaden role, site or tool permissions. `QDT_MCP_WRITE_USER_IDS=29`
still limits writes to jqueisser, including superusers. `run_command` and
`run_script_code` retain their separate permission checks. Account/role changes
and connection revocation apply to the next call. OAuth bearer tokens are only
accepted at MCP, not at public REST endpoints; internal MCP calls reuse normal
REST permission checks. Existing API keys remain supported.

Apply `046_mcp_oauth.sql` before the API. Grant the API database role SELECT,
INSERT, UPDATE and DELETE on its three new tables. The migration is registered
for upgrades and fresh Compose installations. Production rollback files are in
`/var/backups/qdt-oauth-qdt14`; the verified deployment's rollback timer is stopped.
Rollback restores API/frontend/release configuration and retains the additive
tables. No user or role permissions are modified by the migration.

Validation: backend MCP/remote tests; isolated PostgreSQL transaction covering
consent, rejection, exact redirects, audience, PKCE, code reuse, refresh rotation
and replay, disabled user, command/script rights, write-user restriction, REST
boundary and revocation; 50 frontend tests and production build. Public metadata,
registration, consent for jqueisser and browser rejection verified. The browser
test client was denied and received no tokens. A real third-party client's final
login is not yet verified. Client metadata documents and confidential-client
authentication are not implemented; clients must support public-client DCR/PKCE.

Protocol reference: https://modelcontextprotocol.io/specification/2025-11-25/basic/authorization
