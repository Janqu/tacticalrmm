# MCP permissions

Apply `045_mcp_permissions.sql` before starting the updated API. It is included
in `upgrade-database`. The migration is idempotent and does not grant access:
existing ordinary roles must explicitly enable MCP after upgrade.

In the role editor:
- **MCP verwenden** (`can_use_mcp`): permits the MCP endpoint, discovery and reads.
- **Über MCP Änderungen ausführen** (`can_write_mcp`): additionally permits write
  tools; it has no effect without MCP access.

- **Shell-Befehle über MCP ausführen** (`can_mcp_run_commands`): permits `run_command`.
- **Skripte über MCP ausführen/verwalten** (`can_mcp_run_scripts`): permits
  `run_script`, `run_script_code`, `save_script` and SNMP discovery/scans. Backup
  profile creation/updates and starting backups require this too because of hooks.
- Automation policy/item and alert template writes, running automation tasks and
  checks require both execution permissions because these can execute configured
  commands/scripts indirectly. This is intentionally conservative even for
  configurations without executable actions.

Execution grants require MCP access and MCP write access in addition to the
existing action permissions and the server write allowlist. Shell commands can
launch interpreters, so command permission is itself arbitrary code execution;
these flags distinguish entry points, not the capabilities of executable code.

All four permissions are off by default. User and role superusers inherit all four,
following the existing permission model. Installer and agent identities are
always denied. Use an ordinary, scoped role for a read-only MCP integration.

Effective access is the intersection of MCP role flags, existing action
permissions, customer/site scope, and `QDT_MCP_ALLOWED_WRITE_TOOLS`. The latter
remains a startup-time, exact-name allowlist; an empty value denies all write
tools even to superusers. Headers and tool arguments cannot grant permissions.
The MCP tool catalog is not a promise of access: each execution is checked again.

Role and key validity are loaded for each HTTP request and checked again before
tool execution. Revoking access or write permission requires no server restart.
Role edits use the existing role validation, persistence and audit trail. Regular
REST/dashboard permissions are unchanged. No live roles or keys are modified by
this source change.

## Restricting server write access to named accounts

QDT_MCP_WRITE_USER_IDS optionally restricts all MCP write tools to exact,
comma-separated numeric user IDs, including superusers. Empty/unset preserves
the existing role and global-tool policy. A configured list never grants role
permissions or enables tools by itself. Use a numeric ID so renaming a user does
not change the policy. Changing this environment setting requires an API restart
(and a restart of the remote-desktop service, which needs the same value; see
[MCP_SECURITY.md](MCP_SECURITY.md#remote-control-bridge-remote-desktop-service)).

## Service desk and inventory

- Tickets use the same scope and roles as the service desk. Start with
  `get_ticket_options` for site IDs, `list_tickets` for search and
  `get_ticket` for details and the current version. Use
  `list_ticket_assignees` for assignment choices and
  `list_ticket_time_entries` for older time entries.
- Documentation uses the [article tools](MCP_ARTICLES.md).
- Inventory uses `list_inventory_assets` and `get_inventory_asset`. Supply
  a `plan_id` to find placed devices or add a `room_id` to filter to one
  room in that plan.
- `list_inventory_floorplans` lists plans by site with their building names.
  `get_inventory_floorplan` returns rooms, racks and placed devices.
  Create a floor plan to introduce a building label. Room creation requires
  coordinates and dimensions in that plan. Existing rooms can be renamed
  and renumbered. Plan and room changes use the current plan version.

If operators need to enable writes, add the applicable exact tool names
to the existing `QDT_MCP_ALLOWED_WRITE_TOOLS` list:

```text
create_ticket,update_ticket,add_ticket_comment,add_ticket_time_entry
create_inventory_asset,update_inventory_asset,create_inventory_from_snmp,create_inventory_from_agent
create_inventory_floorplan,update_inventory_floorplan,create_inventory_room,update_inventory_room
```

The setting uses a single comma-separated value. MCP role checks and
native service desk or inventory write permissions also apply. Ticket
comments default to internal. A public comment can notify the requester
if the ticket is visible in the customer portal.
