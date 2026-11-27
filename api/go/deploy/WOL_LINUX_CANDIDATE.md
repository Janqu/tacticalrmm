# Linux WOL and installer candidate

Local candidate 2.11.1-qdt16, revision 2; not published or activated.
Artifacts and SHA256SUMS: `docker/qdt-rmm/artifacts/wol-linux-candidate-20261022-r2/`.

The Unix agent now sends MAC addresses and IPv4 masks in `network_config`.
Update the agent and collect fresh inventory while the device is online before
attempting WOL after shutdown. Existing inventory containing only `local_ips`
cannot supply the missing MAC address.

The API ranks all online site agents by matching LAN networks before public IP,
then contacts up to five relays concurrently. Multiple MACs keep their adapter's
broadcast targets. Each relay uses target hints before additional local networks,
with at most eight destinations and a shared two-second UDP dial/write deadline.
Successful UDP sending does not prove receipt or physical wake.

Generated Linux scripts install the existing Debian/Ubuntu/Alpine desktop package
sets and check the executables after installation. XFCE provides a private
maintenance desktop; it does not attach to a GNOME/KDE login. Existing installations
can use `rmmagent/build/linux-remote-desktop/install.sh` for dependencies. Missing
XFCE is now reported explicitly as terminal-only mode in `desktop_issue`.

Validation: targeted agent/API tests including race detection and simulated
package-manager paths passed. Linux amd64/arm64 agent and amd64 API builds passed;
Linux-only diagnostic tests cross-compiled. The installed Go testing package has
a stray `k`; a temporary overlay was used without modifying the installation.
Native Linux desktop runtime, hardware wake and PostgreSQL integration remain
unverified. Follow AGENT_RELEASES.md before publishing; this Linux-only candidate
is not a complete signed multi-platform release.
