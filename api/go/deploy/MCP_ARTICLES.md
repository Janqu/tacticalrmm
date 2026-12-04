# Documentation through MCP

MCP article tools use the same authenticated `/service_desk/articles/` routes as
the RMM editor. `list_articles` supports search, customer, site, category and
tag filters, including a filter for uncategorized articles. It can sort by
latest update, title or oldest update. `get_article`, `list_article_revisions`
and `get_article_revision` read content and its history. The user's site scope
and article read permission apply to every call.

To permit writes, grant the MCP user `can_use_mcp`, `can_write_mcp` and the
existing article write permission (`can_manage_sites`), then add these names to
the server's `QDT_MCP_ALLOWED_WRITE_TOOLS` list:

```text
create_article,update_article
```

`article_draft: true` keeps an article out of the portal and the QDT Hilfe app even
when it is released; `update_article` keeps the current draft state unless
`changes` sets it.

Videos and animated SVGs inside articles have their own tools, see
`DOCUMENTATION_MEDIA.md` ("MCP").

`create_article` needs a visible `site_id`, `title` and `body`. Articles are
internal by default. Publication requires `portal_visible: true` and at least
one target in `portal_client_ids` (whole customers), `portal_site_ids` or
`portal_agent_ids` (devices, QDT Hilfe app only), each within the user's scope;
see `DOCUMENTATION_AUDIENCE.md`. An optional `article_software_name` further
limits access to targets whose inventory contains that exact software name.

Before `update_article`, call `get_article` and use its `record.version` as
`expected_version`. The tool retains fields absent from `changes`, including
customer release settings; the REST API rejects stale versions. Revision tools
read historical content but do not restore it automatically. There is no
article deletion REST route, so MCP does not provide article deletion.
