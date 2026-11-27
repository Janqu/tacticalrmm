# qdt12 Windows desktop helper fix

Activated `2.11.1-qdt12` at
`https://rmm.q-dt.de/rmm-custom/agents/9f24dbafb6e6/2.11.1-qdt12/`.

Root cause: `FILE_WRITE_ATTRIBUTES` is not an allowed CreateNamedPipe open-mode
flag. Windows returned error 87 before the desktop helper could connect.
The agent now uses `PIPE_ACCESS_DUPLEX | FILE_FLAG_FIRST_PIPE_INSTANCE` for
both helper pipes, providing attribute access for the PIPE_WAIT transition.
Client access directions, restrictive ACL, remote-client rejection and peer
process checks are retained.

Native Windows reproduction on ADM1NPL4C3: both old mode combinations returned
87; the corrected mode created the pipe and switched to PIPE_WAIT successfully.
`TestConnectRemoteHelperPipe` passed natively for both data directions, wrong
process rejection and connection timeout. Source changes are in the sibling
rmmagent repository's remote_control_windows.go and its native Windows test.

Windows client and Inno updater were signed with the QDT hardware token.
Both macOS binaries were Developer-ID signed. All six public artifacts passed
verify-agent-release.sh, including Windows signatures and byte-identical payload
extraction. macOS notarization remains pending.

PATHODC21 and ADM1NPL4C3 were updated and both checked in as qdt12. A short
desktop smoke test on each returned status `started` and delivered a frame
(38896 and 33400 encoded bytes respectively). No input was sent and no image
contents were stored or viewed; test sessions were stopped afterwards.
The browser WebSocket path and visual image quality were not checked by this test.

Rollback for the update channel is
`/var/backups/qdt-agent-release-qdt12/rollback.sh`. It restores the prior
configuration; it does not downgrade already updated devices. The activation
rollback timer was stopped after public API checks passed.

Local build artifacts: `/tmp/qdt-agent-qdt12`. Server build artifacts and logs:
`/var/tmp/qdt11-inno-build/qdt12`. Existing qdt11 artifacts remain unchanged.
The installed Homebrew Go testing.go had an unrelated stray `k` syntax error;
builds/tests used the existing intact downloaded Go 1.27.1 toolchain instead.
