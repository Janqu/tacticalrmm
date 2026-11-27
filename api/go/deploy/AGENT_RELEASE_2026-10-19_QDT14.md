# Agent 2.11.1-qdt14

Published at `https://rmm.q-dt.de/rmm-custom/agents/9f24dbafb6e6/2.11.1-qdt14/`.
Windows amd64 client and update installer have verified Authenticode signatures,
timestamps and certificate validation. The extracted update payload matches the
standalone client. Linux amd64/arm64 and Developer-ID-signed macOS amd64/arm64
builds are available; macOS notarization remains outstanding.

Agents announce a maximum capture rate of 30 FPS. The frontend negotiates
5/15/30 FPS with its existing latency-based quality levels and keeps old agents
at 5 FPS. This is an upper bound, not a measured guarantee of 30 delivered FPS.
The actual rate depends on capture/encoding speed, display changes and network.

For missing Linux desktop tools the frontend offers fixed Debian/Ubuntu or
Fedora installation commands with an explicit copy button. It never interpolates
the agent's error text into a shell command or installs packages automatically.

PATHODC21 and ADM1NPL4C3 were each queued once and both subsequently reported
2.11.1-qdt14 with fresh check-ins. No other agents were updated. API/frontend
deployment backup: `/var/backups/qdt-oauth-qdt14`. The first attempt automatically
rolled back because the first post-reload request still reached the old Nginx
worker; the retry waited for the new public frontend and passed all release gates.

Validation: agent remote tests/cross-builds, backend remote/MCP tests, 50 frontend
tests, production build, six-artifact release gate and macOS codesign verification.
Sustained real-device 30 FPS and cross-platform special-character translation
were not validated or changed in this release.
