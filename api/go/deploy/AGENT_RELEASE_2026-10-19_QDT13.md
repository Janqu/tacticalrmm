# qdt13: Windows input and remote connection lifetime

Version: `2.11.1-qdt13`. Public artifacts:
`https://rmm.q-dt.de/rmm-custom/agents/9f24dbafb6e6/2.11.1-qdt13/`.

## Confirmed defects and changes

- Windows helper opened the input desktop without `DESKTOP_JOURNALPLAYBACK` (`0x0020`). Native test on ADM1NPL4C3 returned `SendInput=0`, `Access is denied`, cursor unchanged. With that single additional desktop right, the identical test returned `SendInput=1`, success, cursor moved. The test restored the cursor position and removed its temporary executable/log. No installed agent was replaced for this experiment.
- Remote tickets retained Fiber's borrowed agent ID parameter after the HTTP request completed. `TestRemoteTicketOwnsAgentID` reproduced corruption for desktop and proxy tickets; cloning the ID at storage fixes both. Targeted remote ticket, session, and route tests pass. Production API source was taken from the previously deployed staging snapshot; only the ticket-storage fix was applied. Previous binary SHA256: `bbf47751f3fe129d95eaca94625959b77322a6bacfe57e1db6a08838fae26a46`.
- Caddy configuration reload at 19:05:02 UTC matched the user's WebSocket 1001 disconnect. Reloads occurred every five minutes. Only `/ws/agent/*/remote-control/*` now has `stream_close_delay 1h`, matching the API's maximum session lifetime. Other proxy routes and CrowdSec blocklist imports remain in place. API authorization still revalidates every 30 seconds.

References: [Microsoft desktop access rights](https://learn.microsoft.com/en-us/windows/win32/winstation/desktop-security-and-access-rights), [Caddy streaming reload behavior](https://caddyserver.com/docs/caddyfile/directives/reverse_proxy#streaming).

## Release verification

- Windows client and Inno update installer hardware-signed; signature, timestamp, and revocation verification passed.
- Public release gate verified all six artifact hashes and the byte-identical signed Windows payload inside the installer.
- macOS amd64/arm64 signed and verified with Developer ID. Not notarized.
- Public API advertises qdt13 for all five platform/architecture builds. Empty update dispatch succeeds without queuing devices. Live environment still restricts MCP writes to user ID 29.
- Backups and rollback: `/var/backups/qdt-remote-qdt13/` on rmm.q-dt.de. Automatic rollback timer stopped after public health/release/permission checks passed.
- Updates dispatched once to PATHODC21 and ADM1NPL4C3: queued 2, skipped 0. Both subsequently checked in online with qdt13. Matching pending update records 2354653 and 2354654 were backed up and marked completed after checking version and fresh check-in.
- Browser test on PATHODC21: first ticket connected successfully; right-click on blank desktop opened the Windows context menu. Keyboard Escape sent; concurrent user activity prevented isolating its result.
- Initial Caddy wildcard matcher did not match the route; controlled reload still closed the session. Replaced it with `path_regexp remote_desktop ^/ws/agent/[^/]+/remote-control/[^/]+/$`. Reconnected at 20:22:54 UTC, desktop ready 20:23:00, forced config reload 20:23:09. The same browser session remained connected afterward with live 60 ms agent ping and no new transport diagnostic. Backup of the first rule: `Caddyfile.before-regexp`.

Diagnostic sources and build artifacts: `/tmp/qdt-input-diagnosis/`, `/tmp/qdt-agent-qdt13/`; server staging `/var/tmp/qdt11-inno-build/qdt13/`.
