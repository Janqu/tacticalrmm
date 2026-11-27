# qdt15 release — 2026-10-20

Version 2.11.1-qdt15 published for Windows amd64, Linux amd64/arm64 and macOS amd64/arm64.
Windows client and Inno update package have verified Authenticode signatures, timestamp and CRL. Both macOS binaries pass Developer ID codesign verification; not notarized.
Public artifacts: https://rmm.q-dt.de/rmm-custom/agents/9f24dbafb6e6/2.11.1-qdt15/manifest.json
Release gate verified public hashes and identical signed client inside the Windows update installer.

## Changes

- Windows advertises text_input; validated single printable Unicode codepoints become UTF-16 KEYEVENTF_UNICODE input pairs. Frontend buffers modifiers for Mac Option/Windows AltGr characters while preserving physical shortcut events and legacy agent behavior.
- Virtual keyboard has explicit high contrast colors and 45 special-character buttons. Buttons require the text_input capability and an active stream.
- WoL target/relay WMI fields explicitly map to wmi_detail; relay freshness query explicitly casts its bound timestamp. Both database integration tests pass. NATS fixture now resolves wildcard request inboxes.
- Installer download dialog uses its existing dialog title and width control, a single-column content layout, wrapping commands and masked token field. No installation-token behavior changes.

## Validation and deployment

53 frontend remote tests; seven installer tests; Go remote tests; isolated PostgreSQL WoL permission/audit and relay tests; strict text capability test passed. Production API health/OAuth metadata/auth rejection and installer manifests checked; MCP writes remain limited to user 29.
PATHODC21 and ADM1NPL4C3 reported fresh qdt15 check-ins. Existing pending updates 2354657/2354658 marked complete after verification and backup, no duplicate update dispatched.
HISTOLABOR02 and HISTOLABOR03 WoL requests returned relay-confirmed delivery after deployment; physical boot not confirmed.
Live Windows remote stream advertised 30 FPS and Unicode input capability; virtual keyboard visual appearance checked. Actual special-character insertion and sustained FPS not measured. A later browser view showed WebSocket 1006; connection longevity remains unverified.

API/initial frontend rollback: /var/backups/qdt-unicode-qdt15/rollback.sh. Release rollback timer stopped after public checks.
Installer layout frontend release: /var/www/rmm/releases/qdt-web-installer-20261020-r18. Previous nginx configuration: /var/backups/qdt-installer-r18/frontend.conf.
Full browser verification of installer layout blocked by disconnected browser; build and installer tests passed.
