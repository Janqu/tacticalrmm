# QDT Reports

The QDT Reports toolbar entry opens the report workspace in tacticalrmm-web.
This first expansion provides four built-in templates (customer health,
inventory, patch status and incidents), selectable sections, client/site/device
filters, personal saved configurations, recommendations, CSV downloads and an
isolated browser print/PDF view. Saved configurations contain settings, not
historical report data. They are stored per user on the server.

## Installation

Deploy the backend and frontend together. Before using the new workspace, run
`python manage.py migrate qdt_reports` with the installation's normal settings,
restart the backend and build/deploy the frontend using `npm run build`.
This change does not apply migrations or deploy automatically.

Users need `can_view_reports` or `can_manage_reports` to read reports.
Creating, changing and deleting saved configurations requires
`can_manage_reports`. Superusers retain access. Client and site restrictions
apply to options, report rows, summaries and alerts. Configurations are private
to their owner, including for other superusers.

## API

- `GET /qdt_reports/options/`: permitted clients/sites and management capability.
- `GET /qdt_reports/client/{id}/health/`: current report data. Optional query
  parameters: `site_id`, `monitoring_type` (`all`, `server`, `workstation`),
  `patch_days` (1–365, default 30).
- `GET/POST /qdt_reports/configurations/`: list/create personal configurations.
- `GET/PUT/PATCH/DELETE /qdt_reports/configurations/{id}/`: manage own configuration.

`patch_days` applies only to installed updates, not to historical agent status,
checks or alerts. Pending patches retain the existing meaning: approved but not
installed. Other missing updates are reported separately. Alert summaries count
all matching unresolved alerts; detail rows and CSV contain the newest 500, with
an explicit truncation notice. Recommendations are deterministic suggestions
based on these counts, not a security or availability guarantee.

## Validation

Run `python manage.py test qdt_reports` against an isolated PostgreSQL test
database. The tests cover validation, filtering, site authorization and private
configuration CRUD. The local implementation environment passed Django system
checks, migration/model comparison, input-validation checks, frontend ESLint,
production build, CSV escaping checks and browser interactions using fixtures.
The repository's GHACTIONS credentials were initially rejected by the default
local database. All eight tests have since passed using a separate PostgreSQL
container on port 55439 with the GHACTIONS test user.

## Report archive and comparisons

`POST /qdt_reports/runs/` accepts `name` and `configuration` with the same schema
as saved configurations, but requires a client. It captures fresh server data;
client-provided snapshots are ignored. The UI explicitly calls this “Neu erfassen
& archivieren”, since data can change after generating the live preview.

`GET /qdt_reports/runs/` lists the owner's accessible runs, 25 per page without
snapshot payloads. `GET /runs/{id}/` returns the immutable snapshot and
`DELETE /runs/{id}/` removes it (both under `/qdt_reports`). Editing archived
snapshots is not supported. User or client deletion cascades to their report runs.
There is currently no automatic archive retention/pruning.

`GET /qdt_reports/runs/{id}/compare/?baseline_id={older_id}` compares compatible
runs: same client, exact original site scope, template, device type and patch
window. It returns metric deltas and counts of added/removed device IDs. These
are snapshot differences, not uptime/SLA calculations or a complete event history.

Read access requires current report permissions, ownership and access to the
entire original site scope. Revoking any required site permission hides the whole
snapshot, including from lists and comparisons. Creating/deleting runs requires
report management permission. Archive views retain original names and timestamps.

All eight backend integration tests now pass against a dedicated temporary
PostgreSQL 17 instance, including the first release tests, snapshot immutability,
server-generated contents, comparison constraints and permission revocation.

## Further expansion

Server-generated PDFs, automatic periodic capture,
arbitrary query/template editing and cross-client reports
remain separate follow-up work. No inactive controls for those features are
included in this release.


## Scheduled email delivery

The “E-Mail-Versand” dialog manages personal daily, weekly or monthly delivery
plans. New plans copy the current report selection; editing a saved report later
does not change a delivery plan. Recipients (1–20), local time, IANA timezone and
weekday/month day are editable. Plans can be paused or deleted.

- `GET/POST /qdt_reports/deliveries/`
- `GET/PUT/PATCH/DELETE /qdt_reports/deliveries/{id}/`

The worker renders fresh data with the selected template and sections as an
escaped, self-contained HTML attachment and uses the existing CoreSettings SMTP
configuration. Recipient addresses are visible to each other in To. No automatic
archive snapshot or PDF is created. “Sent” means SMTP handoff, not confirmed inbox
delivery. SMTP setup failures appear in the plan status.

Celery Beat checks due plans every minute. Apply `python manage.py migrate
qdt_reports`, deploy both applications, and restart Django, Celery workers and
Celery Beat. Existing SMTP settings must be configured.

Times use the plan's timezone. Nonexistent spring-forward times and missing month
days are skipped; repeated autumn times run once. Downtime coalesces missed
occurrences into one attempt. Saving a plan recalculates its next future run.

A database row lock and committed reservation prevent two workers claiming the
same occurrence. There is no automatic retry after a failure or ambiguous SMTP
result. A worker crash after reservation can lose that occurrence and leave its
status as “sending” until the next run. Exactly-once email delivery is not
guaranteed by SMTP. Pausing/deleting does not cancel an already claimed send.

Every attempt loads the active owner and current role directly from the database,
requires report management permission and rechecks the entire originally selected
site scope. Revoked access blocks delivery. New accessible sites are included in
client-wide plans. Error messages exposed by the API exclude SMTP credentials.

Validation: 12 reporting integration tests passed against an isolated PostgreSQL
17 database, with SMTP mocked. These cover schedule validation and ownership,
DST/month boundaries, one catch-up attempt, HTML escaping, SMTP failure, revoked
scope, inactive owners and paused schedules, alongside the archive/report tests.


## Inventory and resource templates

Five additional templates are available in saved configurations, previews,
archives and email delivery:

- `software`: installed software by device, version, publisher and install date.
  `software_query` optionally filters software names (case-insensitive, max 120
  characters). Only display fields are exported; uninstall commands are excluded.
- `low_ram`: reported installed RAM below `ram_below_gb` (default 8, range 1–4096).
  This measures capacity in the agent's existing GB units, not live memory pressure.
- `low_disk`: volumes with less than `disk_free_below_percent` free (default 10,
  range 1–100), derived from the reported used percentage.
- `reboots`: devices reporting an outstanding reboot.
- `offline`: devices currently offline or overdue, with last contact.

The health endpoint accepts `template` and these topic filters. New topic reports
include a shared `topic` table, metrics, notes and recommendations used by all
renderers. Client/site/device authorization is applied before inventory queries.
Missing/invalid inventory is counted explicitly. Data is the last reported
inventory, not a live scan; no inventory timestamp is inferred from agent contact.

Software output is limited to 5000 rows with an explicit total/truncation note
in all formats. Narrow the software name, site or device-type filters for larger
inventories. Comparisons require identical relevant thresholds/search filters.
Older archived reports remain readable and are not reinterpreted.

Validation: all 16 backend tests, three existing frontend utility/CSV tests,
ESLint and production build passed. Browser checks with example data verified
the RAM, disk and software tables.

## Detailed computer inventory and SNMP printer report

`inventory` now uses the shared topic table in preview, CSV, print/PDF, archives
and HTML email. It lists computer name, OS, agent/contact status, users, domain
membership/workgroup, public IP, network adapters with IPv4/IPv6, MAC, gateways,
DNS and DHCP, model, serial number, CPU, graphics, installed RAM, physical disks
and every reported volume with capacity and free/used space. Detail rows keep
the printable table narrow. Values come from existing agent inventory; missing
data is unknown. Windows `PartOfDomain` is authoritative for domain membership;
DNS suffixes are not used to infer membership and Entra ID is not detected.

`printers` reports on SNMP devices of type `printer`, including devices without
telemetry and disabled polling. Customer/site permissions apply before reading
devices, measurements or alerts. Agent type filters do not apply. `patch_days`
is reused as the measurement window (1–365 days, default 30) and labelled as a
print-volume period in the UI. No SNMP credentials or raw configuration are
exported, and report generation does not poll devices or send notifications.

The printer report includes identity, IP, status, latest per-metric readings and
their actual timestamps, supply/wear metrics and configured threshold warnings.
Wear components appear only when collected by the existing SNMP mapping/profile.
Percentage readings retain device semantics (remaining material/life or container
fill); missing or invalid percentages are unknown, not empty.

For each `pages.*` counter, volume is last minus first within the selected window,
with the actual sampled interval shown. Any observed reset or invalid sample
invalidates that interval. At least two samples at distinct times are required.
Unobserved boundary times are not extrapolated; only valid `pages.total` differences
are summed, with measured/unmeasured device counts. This does not estimate toner
consumption, cartridge changes or remaining print capacity. Printer snapshots
retain SNMP device IDs for added/removed-device comparisons.

Deploy the backend and frontend together. The linked device-record integration
requires `python manage.py migrate qdt_inventory`. Existing archived reports retain their original contents.
Validation: all 22 reporting integration tests passed against an isolated
PostgreSQL 17 instance, including both WMI layouts, POSIX/missing inventory,
SNMP scope, counter resets/nulls, archive comparisons and escaped HTML output.
