# qdt11 update channel

Activated `2.11.1-qdt11` on 2026-10-19 at
`https://rmm.q-dt.de/rmm-custom/agents/9f24dbafb6e6/2.11.1-qdt11/`.

Published Windows amd64 client + Inno updater, Linux amd64/arm64 and macOS
amd64/arm64. Windows 386 and FreeBSD are not included, as in the previous
active release. No agent update was dispatched during activation.

The Windows updater was compiled from the existing setup.iss with official
Inno Setup 6.3.3 in the resource-limited `qdt11-inno-build` container, then
signed using the QDT hardware token. The official innoextract source was
built there to support extraction of this format. Build logs and source remain
in `/var/tmp/qdt11-inno-build` on the server.

The existing `verify-agent-release.sh` passed for every public artifact,
Windows signing chains and the byte-identical embedded client. The Linux
amd64 and macOS arm64 version commands returned qdt11. Both macOS binaries
passed strict Developer ID signature verification with hardened runtime and
Apple timestamps. macOS notarization remains pending credentials.

Production uses the additional EnvironmentFile
`/etc/rmm-go-trial-agent-release.env`, loaded by the `agent-release.conf`
systemd drop-in. The original qdt10 environment and files are retained.
Public API checks passed for versions, installer availability and an empty
update request using jqueisser's existing key. Runtime MCP write restriction
to user ID 29 was also verified. The automatic rollback timer was stopped
after these checks passed.

Rollback: `/var/backups/qdt-agent-release-20261019/rollback.sh` on the server.
This restores the qdt10 channel, not versions of already-updated devices.

Pending: real-device install/update smoke tests, Windows black-screen fix
confirmation and macOS notarization. Gatekeeper may block unnotarized manual
downloads. Publishing the channel does not establish these runtime results.
