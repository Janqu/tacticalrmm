# Automation Flows through MCP

Flow tools call the same authenticated Go REST routes as the Flow Designer. The
MCP user needs `can_use_mcp` and the ordinary Flow permission for each action:
`can_list_autotasks`, `can_manage_autotasks`, or `can_run_autotasks`. Write tools
also require `can_write_mcp`, `can_mcp_run_commands`, and `can_mcp_run_scripts`.
The existing `QDT_MCP_WRITE_USER_IDS` restriction continues to apply.

Reads (`list_flows`, `get_flow`, `list_flow_runs`, `get_flow_run`) and graph
validation (`validate_flow`) are available without a write-tool allowlist.
Enable only the needed write names in `QDT_MCP_ALLOWED_WRITE_TOOLS`:

```text
create_flow,update_flow,publish_flow,set_flow_enabled,delete_flow_draft,run_flow,pause_flow_run,continue_flow_run,confirm_flow_run,abort_flow_run
```

Creating or changing a Flow saves an inactive draft. Supply `name`, `graph`,
`layout` (use `{}` when empty), and `agent_ids`. The graph uses
`schema_version: 1`, `nodes` (`id`, `type`, `config`) and `edges` (`source`,
`port`, `target`). Validate it before publication. For updates, publication,
enabling, and deletion, first call `get_flow` and pass its current
`draft_revision`; stale revisions return HTTP 409. Publication creates an
inactive version; call `set_flow_enabled` explicitly for automatic triggers.
Webhook publication returns the token only once.

`delete_flow_draft` removes only never-published drafts. Disable a published
Flow to retain its version and run history. Manual runs require agent IDs from
the published scope. Debug runs allow one device; inspect `get_flow_run` before
`continue_flow_run` or `confirm_flow_run`.
`pause_flow_run` pauses a queued step or requests a pause after a running step
finishes. The current action completes and its result is saved. The paused run
holds the device's Flow slot for up to 24 hours; `continue_flow_run` resumes it.
