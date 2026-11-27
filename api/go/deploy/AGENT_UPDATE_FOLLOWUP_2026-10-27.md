# Remaining agent updates — 2026-10-27

At the final audit, 144 of 628 inventory records reported qdt15. Of the 484 older records, only srv03-kmhu had a heartbeat in the preceding five minutes. Older records include disconnected devices and previous identities of already updated devices; the count does not establish 484 failed installations.

## Verified repairs

| Device | Repair and evidence |
| --- | --- |
| DESKTOP-TE6OOHJ | Started stopped agent, received update acknowledgement, fresh qdt15 heartbeat. |
| QDTServiceEichwaeldchen | Started stopped agent, received update acknowledgement, fresh qdt15 heartbeat. |
| LAPTOP-JPK4V1E7 | Existing identity and service remained but the agent executable was missing. Restored with the published installer after SHA-256 and Authenticode validation; fresh qdt15 heartbeat. |
| pve-Folkbertus | Configured DNS server did not resolve the RMM hosts. Verified the public addresses separately and HTTPS connectivity with certificate validation. Added a scoped hosts entry, backed up the previous binary, installed the checksum-verified qdt15 executable and restarted only tacticalagent; fresh qdt15 heartbeat. |
| qdt-deponie | Old service ran without current telemetry. Verified existing identity, backed up its executable, installed the published checksum- and Authenticode-verified installer; fresh qdt15 heartbeat. |
| srv03-kmhu | Server 2012 R2 rejected qdt15 as an invalid application for the OS. Restored its previous upstream 2.11.0 release, verified against the SHA-256 supplied by the official GitHub release API. The upstream installer is unsigned. Successful installation, running service and fresh 2.11.0 heartbeat verified. No Windows reboot. |

The three manually repaired devices with old pending targets (501, 559, 561) had those rows backed up privately on the server, retargeted to the actual qdt15 installation with `previous_target` retained, and completed by the ordinary resolver after fresh version evidence. No inventory records were deleted.

Five old Linux identities resolved through MeshCentral to configurations already using newer agent IDs on qdt15. Their current installations were inspected without restarting or reinstalling them. The old inventory identities remain for review.

## Compatibility guard and production artifacts

The published Windows agent PE header requires OS/subsystem 10.0. Both manual and automatic update claims now require Windows inventory with a reported build >=10240. Missing build data is skipped. Linux/macOS retain their existing behavior. Seven Windows inventory records have older builds. srv03-kmhu remains on its restored compatible version; qdt15 requires an OS upgrade there.

Current scoped API `/opt/rmm-go-trial/installer-api`: SHA-256 `8ee42137e6d503000b4a6cae2f498a19c3011b333b68836a9a385ce828080227`.

Current jobs `/opt/rmm-go-trial/agent-update-jobs`: SHA-256 `c2878a5571de2a10590911a94d4d009596fafc7afdcbb2d471aebb6b5890fc2b`.

Artifacts `api-compat` and `jobs-compat` remain in `/var/tmp/qdt-agent-update-repair-20261027`. Previous binaries, verification marker and preflight nginx backup are in `/var/backups/qdt-agent-update-repair-20261027/compatibility`. Primary API and frontend were not redeployed by this repair.

Race-enabled update/API/jobs regression tests, isolated PostgreSQL tests, compatibility boundary tests and Go vet passed. The public API safely skipped a qdt15 request for srv03-kmhu without changing its pending action. A final automatic-update dry run selected 484 older records and found zero currently due. Existing timers remain enabled.

## Remote Desktop on ADM1NPL4C3

The subsequent [live desktop test and compatibility fix](REMOTE_DESKTOP_ADM1NPL4C3_2026-10-27.md) verified picture, input and reconnect, and removed the need for the manual fallback described below.

The newer frontend called `/agents/:agent_id/remote-control/preflight/`, which the older primary API returned as 404. Nginx now forwards only that route to the scoped API on 18084. The public request returns 200 for authorized access and 401 without credentials. The qdt15 agent answers the reachability probe but lacks the newer diagnostics RPC, so the frontend offers **Ohne Vorabdiagnose verbinden (älterer Agent)** after reloading. Actual ticket creation and WebSocket traffic remain together on the primary API. A live desktop/control session was not exercised; the browser automation profile was already occupied and was left untouched.

Future nginx deployments must preserve the seven installer/update exact routes plus this bounded preflight route. Do not move only ticket creation to a different process from its WebSocket endpoint; tickets are process-local.

## Remaining limits

MacBook-Pro-von-Till.local stopped responding to both agent and independent MeshCentral probes after the earlier dispatch. PC-PStahl is visible through MeshCentral but repeated shell diagnostics did not complete; no destructive repair was attempted. Other disconnected devices can only be updated when reachable. FreeBSD has no published QDT update package.

pve-Folkbertus retains `/etc/hosts.before-qdt-update-repair-20261027` and `/usr/local/bin/tacticalagent.before-qdt15-20261027`. The temporary hosts entry maps only `api.q-dt.de` and `rmm.q-dt.de` to verified address `142.132.165.65`; TLS verification remains enabled. Remove that entry once the site's DNS resolves those names again, and review it before an RMM server address change. General DNS settings were not modified.
