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
