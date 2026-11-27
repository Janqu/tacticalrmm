# ADM1NPL4C3 live remote desktop test — 2026-10-27

Tested in the user's existing Chrome RMM tab against agent `KvwLBEzIczQLSVYxXbcMBYXadSLBqVCIyTqXzlzT`, published agent qdt15. The existing authenticated browser session was used; no browser credentials were extracted or changed.

## Live results

- Windows console session 1 was listed and explicitly selected. RDP listener 65536 remained disabled as expected.
- The actual desktop picture rendered at 1920×1080.
- Remote pointer clicks opened the Windows Start menu and a new, empty Editor window.
- Physical keyboard events entered `qdt test`; Control+A, Backspace, Shift+Q/D/T and Enter correctly produced `QDT` followed by a new line.
- The connection diagnostic measured approximately 41 ms Browser–RMM–Agent round trip. The frontend selected its high-quality preset, capped at 30 frames/s; this is a configured limit, not a measured frame-rate result.
- Only the test text was removed. The empty test window was closed; no document was saved.
- After cleanly ending the session, the ordinary reconnect button reached session selection without the older-agent warning. Automatic Windows session selection then rendered the desktop again.
- The final test session was explicitly ended. The user's browser tab remains open, ready for reconnect; the Windows user was not logged off.

Local visual evidence: `/tmp/adm1npl4c3-remote-input-test.png` and `/tmp/adm1npl4c3-remote-reconnect.png`.

## Compatibility repair

The qdt15 Windows agent reports working desktop capabilities through `health` but does not implement the newer `remote_preflight` RPC. Consequently the new frontend unnecessarily required **Ohne Vorabdiagnose verbinden (älterer Agent)** even though this published agent could render and control the desktop.

After a native preflight request fails, the API now checks health before falling back to ping-only diagnostics. It accepts health as desktop readiness only for Windows `auto` mode, with a fully validated bounded response, `available=true`, and all of `session_lifecycle`, `desktop_frames`, `desktop_input`, and `windows_sessions`. Existing response filtering and user permission checks remain in force. Linux, non-auto modes, malformed health, and incomplete capabilities retain their existing unsupported/unreachable behavior. Native preflight remains preferred.

Targeted unit tests and race-enabled tests cover the accepted qdt15 capability set, rejected platforms/modes, malformed fields, missing capabilities and unavailable desktops. Go vet passed. Public preflight for the actual device returned HTTP200, Windows/qdt15, `reachable=true`, `ready=true` and no issues after deployment. The new flow was then verified in the browser by reconnecting and rendering the desktop again.

## Production

Only the scoped API service `rmm-go-installer` was updated. Current `/opt/rmm-go-trial/installer-api` SHA-256: `623005eabd50a3cc7ee4ea72119ad4d6f5509d564833ef3329af709fe7bb4cd6`. Artifact `/var/tmp/qdt-agent-update-repair-20261027/api-remote-preflight`.

Previous API binary and verification marker: `/var/backups/qdt-agent-update-repair-20261027/remote-preflight`. To roll back this compatibility fix, atomically restore that directory's `installer-api` to `/opt/rmm-go-trial/installer-api` with mode755 and restart `rmm-go-installer`. The prior compatibility guards and nginx preflight route remain in that previous binary/configuration.

The primary API, desktop ticket creation and WebSocket routing remain together in their existing process. Nginx configuration, frontend, scheduled jobs and agent binaries were not changed by this live-test repair.

Multiple physical monitors, UAC/secure desktop, clipboard and file transfer were outside this picture/input test.

## Extended follow-up and signed pilot (23:34 CET)

The extended test found two additional production problems: browser upload chunks failed CORS preflight, and rapid keyboard input was corrupted through the older primary desktop API. Both were repaired and retested on ADM1NPL4C3.

### Signed agent and ordered input

Built Windows amd64 candidate `2.11.1-qdt16` from the existing agent working tree, including its bounded FIFO input dispatcher and Windows desktop reattachment changes. Targeted dispatcher/clipboard/monitor tests passed, and dispatcher race tests passed. The binary was signed interactively with the QDT hardware token; Windows Authenticode, the QDT leaf serial `0F5FB2264783B665D34348D104A3987D`, and SHA-256 were checked before installation. No PIN was stored in the signing script.

- Installed candidate SHA-256: `4098bf4575962870b5a9adab76bfa15721bb540a34cfc99ba28c425ccc77127c`.
- Previous qdt15 SHA-256: `8ebdaa4655e9b7d1c836bcca1736e9d21640a0b346ea7e522f5b9b0e8b37f5a5`.
- Protected local staging/backup: `C:\ProgramData\TacticalRMM\qdt-remote-pilot-20261027`, accessible to SYSTEM and Administrators.
- Immutable server artifact: `/var/www/rmm-custom/agents/9f24dbafb6e6/candidates/adm1npl4c3-remote-20261027/qdt-rmm-agent-2.11.1-qdt16-windows-amd64.exe`.

An independent SYSTEM process exchanged the binary after stopping the service. A temporary six-minute SYSTEM rollback task was installed first. The initial script RPC disconnected during the service restart, but a fresh qdt16 heartbeat, successful new script RPC, running service and exact installed hash confirmed success. The confirmation marker was written and the temporary rollback task removed. The old binary remains available for manual recovery. Global release selection remains qdt15; this candidate was installed only on ADM1NPL4C3.

Updating the agent alone did not resolve rapid input through primary API 18083: the sequence `remote test` rendered as `remote tttt`, while individually spaced keys worked. Both ticket creation/deletion and desktop WebSocket for this exact agent were then routed together to the existing current API 18084. Identical rapid input rendered exactly as `remote test`; selecting/copying it and retrieving the remote clipboard confirmed all 11 characters exactly. This comparison identifies the older central desktop path as an additional required correction; the pilot retains the current API path.

Nginx backup before this device-only route: `/var/backups/qdt-agent-update-repair-20261027/adm1npl4c3-remote-route/rmm.conf`. The new location precedes the general `/ws/` regex and matches only this agent's `/agents/<id>/remote-control/session/…` and `/ws/agent/<id>/remote-control/…` paths. `nginx -t` passed and the public ticket OPTIONS response carries `X-QDT-API: go-adm1npl4c3-remote-pilot`. To undo only this routing change, remove that pilot location, validate nginx and reload; keep ticket and WebSocket routing together. Do not restore an entire old nginx backup over subsequent unrelated changes.

### Clipboard and files

Unicode clipboard push/pull preserved the exact marker `QDT-Zwischenablage 2026-10-27` followed by a newline and `ÄÖÜ äöü ß € — ✓`. Pasting through the virtual keyboard displayed this text correctly in a new Windows Editor document. Remote copy back to the browser also passed. The Unicode round trip and actual paste were repeated successfully after qdt16 and the pilot API route.

Upload initially failed because primary API CORS omitted `X-File-Offset`. The shared API CORS allowlist now includes `X-File-Offset` and `X-File-SHA256`, with a preflight regression test covering the trusted origin and rejecting an untrusted origin. Targeted normal and race tests passed.

The production repair adds only the required allowed headers in an nginx location matching upload chunk URLs, while proxying to the original API 18083 where upload state lives. Upstream origin checks and authentication remain intact. Backup: `/var/backups/qdt-agent-update-repair-20261027/file-upload-cors/rmm.conf`. Configuration validation, reload and public preflight passed. Neither API binary was replaced in this follow-up.

The browser uploaded a newly created 2,097,188-byte test file with a Unicode filename, then downloaded it again. Original, remote Windows file and both browser downloads (including a repeat after qdt16) all had SHA-256 `10bdbeae2cab67e4a8e3071b0b221e1bf84e6148d06b9380f944bd2dfa510fb6`. The filename retained its decomposed Unicode umlaut. After verifying the test directory contained only this exact file and hash, the remote file and directory were removed. Local download evidence remains in Downloads.

### Hardware and UAC limits

Windows capture reports only one active 1920×1080 monitor. Switching between All displays and Display 1 worked before and after the agent update. A genuine two-monitor layout, negative coordinates and cross-monitor dragging remain untested on physical hardware.

UAC is enabled with secure-desktop prompts (`EnableLUA=1`, `ConsentPromptBehaviorAdmin=5`, `PromptOnSecureDesktop=1`). The logged-in Administrator already has high integrity (`S-1-16-12288`); launching Editor with Run as administrator produced no consent process or prompt. Consequently an actual UAC secure-desktop dialog could not be exercised in this session. No UAC policy, account credentials or login state was changed. This is not a successful UAC-dialog test.

The own Editor test text was cleared, the empty window closed, the test clipboard cleared and the desktop session explicitly ended. The Windows user remains logged in. Final checks show a fresh qdt16 heartbeat and active primary API, scoped API and nginx services.

Visual evidence: `/tmp/adm1npl4c3-qdt16-input-ok.png`, `/tmp/adm1npl4c3-qdt16-clipboard-ok.png`, `/tmp/adm1npl4c3-qdt16-file-download-ok.png`, and `/tmp/adm1npl4c3-monitor-inventory.png`.
