# RustDesk integration (Windows x64, macOS and Linux)

RMM manages installation and local health through the authenticated agent's NATS
subject. The RustDesk Pro API, hbbs and hbbr remain separate services. No server
admin token or shared unattended-access password is sent to endpoints.

## Starting a session

"Mit RustDesk verbinden" (device menu, the RD badge, a ticket, the mobile app) opens
the local RustDesk client. From the device menu and the mobile app a device that is
not ready is first installed, configured or restarted after one confirmation.
If the agent is offline the link from the last server sync is used.

With "Beim Verbinden automatisch anmelden" (global settings, default **off**) the
agent sets a random password per connection through `rustdesk --password` and
replaces it with an undisclosed one after ten minutes. Running sessions continue.
This **overwrites the device's permanent RustDesk password**, so address-book
passwords stop working. It needs an agent supporting the `password` action and a
client which accepts password logins; otherwise the client asks as before. The
password is briefly visible in process lists on both machines. Expiry survives restarts:
after an agent restart the password is replaced immediately. Devices matched
only by hostname never get a password in ticket links, and consent-required devices
stay blocked.

Linux: installation uses the published DEB through the RMM rollout or, with the
optional `linux_amd64_*`/`linux_arm64_*` URL/SHA-256 pairs in global settings, the
agent. Status, configure, restart and session passwords use the agent (root,
`rustdesk.service`). Install, update and uninstall share permissions and audit.

## Rollout

1. Build and deploy the updated Go API, `../tacticalrmm-web` frontend and Windows
   x64 `../rmmagent`. Apply migration `049_rustdesk.sql` using the existing
   `upgrade-database` command (preview first); new Compose databases mount it too.
2. In global settings → RustDesk enter hbbs host/port, hbbr host/port, HTTPS Pro
   API URL and the public server key. Enter a stable HTTPS URL for the **raw
   Windows x64 RustDesk client EXE**, plus the SHA-256 of that exact release.
   Do not use the NSIS setup wrapper, a page URL, an expiring token URL or an
   unattended-access password. The supported installation/service name is
   `RustDesk`, under `%ProgramW6432%\RustDesk\rustdesk.exe`.
3. Open a Windows device's action menu → RustDesk. Confirm a device change and
   select Install. Existing installations are not overwritten; Configure changes
   only the server options. The agent checks the download digest before execution.
4. The dialog polls the agent while the operation runs. Success requires a
   running service, a numeric RustDesk ID and all four expected server options.
   RMM stores the reported ID against its authenticated agent identity and refuses
   duplicate IDs across devices. Client/site scope follows that RMM device.
5. Connect launches the local technician client with an explicit server and public
   key. RustDesk still requires its own authentication/consent and server ACLs.

## Permissions and operational boundaries

Settings require `can_edit_core_settings`. Device status requires `can_use_mesh`
and access to the device's site. Installation/configuration/restart additionally
require `can_edit_agent` and `can_send_cmd`. Connect requires the existing full
remote-control permissions, including input and clipboard.

Actions are audited as **requests**, not completed remote sessions. Starting the
desktop client does not prove a connection succeeded. Session authorization and
session audit remain RustDesk's responsibility; RMM roles are not automatically
mirrored into Pro-server ACLs. Keep both permission sets aligned before rollout.

Status is collected on opening/refreshing the dialog and during operation polling.
`sync-rustdesk` (every 15 minutes, or manually) also asks up to 40 online agents
(2.11.1-qdt21 or newer) for their status and stores the reported ID: each agent about
once a day, unanswered attempts again after two hours. This is read-only on the device
and needs `NATS_URL` (and its credentials) in the job environment and complete server
settings including the API token. A stopped/unreachable agent does not remove its
previously known ID. If the agent reports that RustDesk is not installed, the ID is
cleared (unless an operation failed) and checked again after two hours; the hostname is used again only once the RustDesk server has seen the device
after that check. An operation runs for at most seven minutes (a macOS
rollback up to two more) and rejects
overlapping operations. After an uncertain transport error, refresh status before
retrying. Restarting the RustDesk service can disconnect existing sessions.

No global deployment, service restart, migration or production change is performed
just by saving settings. Existing remote access remains available.

## Acceptance on a Windows test machine

- Fresh install: verify configured server/key, numeric ID, running service and a
  technician connection using the intended RustDesk consent/authentication.
- Existing install: Install refuses replacement; Configure preserves password
  and unrelated options; Restart stops/starts only the RustDesk service.
- Wrong checksum, unavailable download, missing service, offline/old agent:
  report an error and never claim a verified installation or connection.
- Cross-site and restricted roles: status/management/connect are denied by API.
- Duplicate IDs: refuse the second device mapping and connection launch.

Automatic client updates, Pro-server ACL synchronization,
remote-server online status and importing session audits are subsequent work.

## macOS (Apple Silicon and Intel)

Use the two additional DMG URL/SHA-256 pairs in global settings. The agent chooses
by its native architecture (`arm64` or `amd64`); it never falls back to the Windows
EXE. Existing Windows settings remain valid and leave macOS deployment disabled.
Deploy native agents for the Mac architecture; an Intel agent under Rosetta selects
the Intel package. No further database migration is needed (settings are JSON).

The DMG must contain `RustDesk.app` at its root, use the standard RustDesk bundle
and service names, and pass macOS Gatekeeper assessment (signed and notarized).
Unsigned development DMGs are rejected. It must include the bundled
`Contents/MacOS/service --write-plists` helper provided by this client fork.
Downloads are hash-checked, mounted read-only and copied without replacing existing
apps. The resulting bundle is root-owned; installer images are detached afterward.

The root RMM service installs/starts the system LaunchDaemon and the active user's
LaunchAgent. A desktop user must be logged in for configuration and ID verification.
Both launchd jobs must report running. Existing user-writable app bundles are not
executed as root: deploy a root-owned, trusted installation first. A failed copy is
left for inspection rather than deleting an app which may need recovery.

Screen Recording and Accessibility consent must be granted for RustDesk under
System Settings → Privacy & Security. RMM neither grants nor claims to check these
permissions. No TCC database changes or security bypasses are performed. A running
service and valid ID do not guarantee that the desktop can be viewed or controlled.

Acceptance: test fresh install and existing installation on Apple Silicon and Intel,
login/logout, denied/granted privacy permissions, wrong checksum and service restart.
The runtime privacy/desktop checks require actual Mac sessions; compile tests alone
cannot prove a successful remote-control session.
