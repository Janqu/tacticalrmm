# MCP operator write policy

MCP write/execution tools are disabled by default. This is enforced before tool
dispatch, not just advertised as a client annotation. Read tools retain existing
API-key, role and site authorization. The web/REST API is unchanged.

An operator can enable exact tool names through the API service environment:

```text
QDT_MCP_ALLOWED_WRITE_TOOLS=verify_backup,create_backup_profile,update_backup_profile
```

Restart the Go API after changing this setting. Empty/unset means no writes;
wildcards, case variants and unknown names grant nothing. Disabled tools remain
in the catalog with a DISABLED description and calls return a tool error without
contacting the internal API. Headers and tool arguments cannot override the gate.
The policy is global to this API instance; existing per-key permissions still
apply and a grant never elevates the API key's role.

## Remote-control bridge (remote-desktop service)

With `QDT_REMOTE_DESKTOP_URL` set, the API forwards the `remote_*` MCP tools to the
remote-desktop service (`cmd/remote-desktop`, `rmm-go-remote-desktop.service`,
`127.0.0.1:18088`). That service checks the write gate **again in its own process**
and reads both variables from its own environment:

```text
QDT_MCP_ALLOWED_WRITE_TOOLS=<same value as for the api>
QDT_MCP_WRITE_USER_IDS=<same value as for the api>
```

Put them into the remote-desktop unit exactly as for the api. Production: copy the
`mcp-policy` drop-in of the api service to
`/etc/systemd/system/rmm-go-remote-desktop.service.d/`, then run
`systemctl daemon-reload` and restart both services after every change. Without the
allowlist the bridge refuses every remote write tool (`remote_open`, `remote_action`, …)
and logs `MCP remote bridge has no QDT_MCP_ALLOWED_WRITE_TOOLS` at start. Without the user
list it does not repeat the account restriction that the api already applied.

## Least privilege

- Use a dedicated non-superuser MCP API key scoped to the required sites.
- Enable only operations needed for the workflow; do not copy the entire tool list.
- Keep `run_command`, `run_script_code`, `run_script`, `save_script`, automation
  mutation/execution, service control, reboot, process termination, restore,
  key copying and delete/archive tools disabled unless explicitly required.
- Backup profile creation/update can configure executable hooks; it is not an
  innocuous metadata edit. Script-run permission is checked by the existing API.
  Starting a backup can execute hooks already attached to that profile.
- A script-execution grant can perform arbitrary actions under the agent account.
  Regex command filters are defense-in-depth, not a sandbox. Do not give the MCP
  principal permission to modify this API service/environment through another tool.
- Use client-side human confirmation for enabled sensitive operations, but do not
  mistake an argument such as `confirmed=true` for a trusted approval.

This gate is an operator allowlist, not a single-use approval workflow. It does
not restrict direct REST access with the same API key, replace host permissions,
prevent sensitive data appearing in permitted read results, or add rate limiting.
Revoke/rotate compromised keys and keep untrusted read output out of instructions.

## Rollout impact

After deploying this code, existing MCP writes stop unless explicitly listed.
Review the necessary workflow before enabling names. No production environment
has been changed by the implementation itself. Unit/protocol tests exercise all
catalogued write tools, wildcard/argument/header bypass attempts, isolated grants
and downstream 403 propagation; database-backed authorization tests remain opt-in.
