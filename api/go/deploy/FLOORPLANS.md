# Site floorplans — initial editor

Initial editor deployed on 2026-10-16: frontend release
`qdt-web-floorplans-20261016-r11`, Go service `rmm-go-trial`, migration 042.
Backup: `/var/backups/qdt-floorplans-20261016/` (database custom dump,
previous API binary and frontend configuration). Dump TOC verified; no restore
drill performed. Floorplan PostgreSQL tests passed on a dedicated empty server
test database (empty after rollback; cleanup pending because SSH authentication
became unavailable). Authenticated site selection and plan list
verified in the browser; no production plan written during smoke testing.

The authenticated `/floorplans` frontend uses the Go-owned
`/qdt_inventory/plans/` endpoints. A site can own multiple named plans, grouped
by a building label. Plans contain rectangular rooms (name and optional number)
and physical placements of existing inventory assets.

## Deployment

1. Back up the database using the existing deployment procedure.
2. Apply `migrations/042_inventory_floorplans.sql` with `ON_ERROR_STOP=1`
   in a transaction before deploying the Go API. The Go database upgrader and
   fresh Compose initialization also include this migration.
3. Deploy the Go API, then the frontend. Do not deploy only the frontend: the
   editor requires the new API routes and tables.
4. Check with both a site reader and a site manager: listing, new plan, room,
   placement, save/reopen, and stale-version rejection.

To roll application code back, leave the additive tables in place. Do not drop
the tables: they contain user-authored plans. The placement invalidation trigger
remains active when an inventory asset changes site.

## Access and consistency

- Inventory read/manage permissions and client/site scopes apply to every route.
- A physical asset can be placed on only one plan. Placement requires a visible
  asset from that exact site. Future network diagrams must use separate logical
  representations, not duplicate physical placements.
- Updating a plan requires its expected version; concurrent edits are rejected
  instead of silently overwritten. Plan site cannot be changed.
- Moving an asset to another site clears its old physical placement. Deleting an
  asset or site cascades to the corresponding placements/plans.
- Room numbers are unique within a plan in this first version; use floor-prefixed
  numbers such as `EG-012`. Building-wide room uniqueness is not yet enforced.
- Existing inventory free-text `location` is preserved, not automatically rewritten.
- Coordinates are relative drawing units, not measured architectural dimensions.

## Deliberately not in this slice

Background image/PDF import, switch/patch-panel ports and cable
connections, automatic discovery-based room assignment, and automatic location
text synchronization. No IP address is used to infer a physical room. Public
agent IPs must not be presented as LAN addresses.

## Visual editor extension

Apply migration `043_inventory_placement_icon.sql` before the extended API.
Rooms can optionally contain `vertices` (3–32 points; legacy rectangle fallback)
and `openings` (door/window, wall index, fractional start offset, width in drawing
units). The server rejects self-intersections, invalid wall openings and device
positions outside their selected polygon. Existing records remain compatible.

Device placements optionally override their category icon: computer, server,
printer, switch, firewall, display, phone, access_point, router, ups, nas, rack,
other. The empty value uses the inventory category. These symbols are visual
metadata, not evidence of discovered device capabilities or connections.

Room `fixtures` represent network and power sockets independently of inventory:
`{id, kind, label, x, y}` with `kind` network_socket or power_socket, at most
128 per room. Positions must remain inside the room polygon. Labels are plain
text (up to 120 characters); a socket marker is not yet a switch-port connection.

## Rack cabinets

Apply `044_inventory_racks.sql` after migrations 042 and 043, before deploying
the API and frontend. It adds rack JSON and optional placement columns without
deleting existing plans or devices. Leave these columns in place on rollback.

Each plan supports up to 100 named cabinets in existing rooms, with 1–60 rack
units (default 42 in the editor). Unit 1 is at the bottom; a device occupies its
starting unit and the following units upwards. Existing site inventory assets
can be mounted using `rack_id`, `u_start`, and `u_height` on their single physical
placement. Server validation rejects overlaps, overflow and mismatched rooms;
mounted devices inherit the cabinet's coordinates. Rack removal must explicitly
unmount its devices, not delete inventory. Normal permissions and optimistic
version checks still apply.
Updates from older editors that omit rack data are rejected when the saved plan
already contains cabinets, so a stale browser cannot silently dismantle them.

This is a front-view occupancy plan, not a check of weight, depth, rails, power
budget or cooling. Rear mounting and port/cable mapping are not included.
Before release, verify migration reapplication and save/reopen against PostgreSQL,
and mounting, moving, unmounting and cabinet removal in the browser.

## Release 2026-10-17

Visual editor and rack extensions deployed together as frontend
`qdt-web-racks-20261017-r12`; migrations 043/044 applied transactionally as
`cetvwjar`. API replaced and `rmm-go-trial` restarted; nginx validated and reloaded.
Backup: `/var/backups/qdt-racks-20261017/` (752 MB custom database dump with
readable TOC, previous API and frontend configuration). No restore drill performed.
All focused Go floorplan tests, including PostgreSQL persistence and repeated
migrations, passed against isolated `qdt_floorplan_test_20261016` before rollout.
20 frontend tests passed. Public `/floorplans` serves the new release and API
`/qdt_inventory/plans/` returns 401 without authentication, as expected.
Interactive authenticated browser verification remains pending.

Frontend index SHA256: `7ab5399b787620fad006dd1dac43e61882c75abb01a7b95bb01728e2de44b44a`.
API SHA256: `c9aedb320a4e9f35277703407915733d7431c282a2d917b073df9b48726ade3b`.
Direct SSH became unavailable mid-preparation; deployment succeeded through the
existing configured jump host. Do not disable host-key checks to work around this.

### Frontend r13 — direct door/window positioning

Deployed `qdt-web-openings-20261017-r13` on 2026-10-17: click a wall to place an
opening and drag existing openings along their wall. Local collision and wall-end
checks, numeric drawing-unit distances and drag cancellation are covered by the
22 passing frontend tests; TypeScript/Vite build passed. API and database unchanged.
Previous nginx configuration: `/var/backups/qdt-racks-20261017/frontend.r12.before-r13`.
Index SHA256: `aef0181299be66315c69540ec923a966bc3cfc3dfc58d4601df3e4da34150766`.
Nginx validation/reload and service status passed. Interactive mouse/touch browser
verification remains pending.

### Frontend r29 — placement preview and alignment

Deployed `qdt-web-floorplan-polish-20261027-r29` on 2026-10-27, replacing the
then-active `qdt-web-maintenance-20261027-r28`. Adds door/window placement preview,
collision feedback and wall start/center/end alignment. API/database unchanged.
27 targeted frontend tests and TypeScript/Vite build passed. Nginx validation,
reload, service checks, public HTML hash and entry JavaScript HTTP 200 passed.
Index SHA256: `884881a2c0b495099c41f779911cdadefef5ca0d67401a90ba370b548cee4660`.
Previous configuration: `/var/backups/qdt-floorplan-polish-20261027-r29/frontend.conf.before`.
The r28 release remains available for rollback. Interactive browser verification
of this release remains pending.
