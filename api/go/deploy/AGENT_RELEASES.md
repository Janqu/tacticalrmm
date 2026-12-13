# Agent release contract

Installer, manual updates and scheduled updates use the existing versioned
`manifest.json` (`version`, `artifacts[].file`, `artifacts[].sha256`).
Windows installer executables and Inno update packages are different artifacts:

- Install: `qdt-rmm-agent-VERSION-windows-ARCH.exe`
- Update: `tacticalagent-vVERSION-windows-ARCH.exe`
- Linux/macOS: `qdt-rmm-agent-PLATFORM-ARCH`, inside the immutable VERSION directory.

A missing manifest entry is unavailable, never replaced with a guessed filename
or an older version. The installer availability endpoint requires install rights.
The UI disables generation if no matching package is published. Generation
also checks HTTP HEAD availability; scripts verify SHA-256 before execution.
PowerShell additionally requires a valid Authenticode signature. Manual downloads
include version and SHA-256 metadata but cannot enforce execution-time verification.

## Build installer and updater together

Use the existing builder's release mode from the repository root:

```sh
go run ./api/go/cmd/build-agents/main.go \
  --source ../rmmagent --output /secure/qdt-releases \
  --release-version 2.11.1-qdt11 \
  --inno-compiler /path/to/iscc --innoextract /path/to/innoextract \
  --snmp-module ''
```

This is a candidate version, not a published release. Configure signing as
specified in [SIGNING.md](../../../docker/qdt-rmm/SIGNING.md). Each Windows client
is built and signed once, then embedded in its signed Inno update package.
Extraction with archive verification must prove that the embedded client matches
the installation download. The manifest records both hashes and the update's
`payload_file`/`payload_sha256`. All six platform builds and both update packages
must pass before the immutable version directory appears. Existing versions are
never replaced. Omitting `--snmp-module ''` also builds the existing SNMP probes.

Use Inno Setup 6.3+ and an extractor compatible with the exact compiler format.
The installed innoextract 1.9 cannot read the existing qdt10 package; extraction
failure blocks the release, it does not prove archive corruption. For Wine, use
an executable compiler wrapper that translates source/output/template paths.
The builder requires signing and does not change the active RMM release.
A virtual display driver is a separately validated release, not an automatic
addition to this client package. Full walkthrough: `rmmagent/docs/client-release.md`.

## SNMP probe delivery

Agents install `qdt-snmp-probe` themselves through the API
(`GET /api/v3/snmp-probe/manifest/` and `/download/`, agent token, 6 downloads
per agent and hour). The API reads `qdt-snmp-probe-PLATFORM-ARCH[.exe]` from
`SNMP_PROBE_ARTIFACT_DIR`, first from the `LATEST_AGENT_VER` subdirectory, then
flat. Mount the release directory read-only into the API (compose:
`/app/agent-artifacts`). Unset or missing files answer `available:false`.
Release builds also pass the signed probe to Inno as `/DSNMPProbeSource`.

## Publish

1. Build and sign the Windows files. Write hashes of the **signed** files into
   the manifest. Do not label an unsigned file as verified.
2. Upload files and manifest to a new immutable `/VERSION/` directory; do not
   change the active API release yet or overwrite an existing release.
3. Run `bash api/go/deploy/verify-agent-release.sh LOCAL_DIRECTORY HTTPS_VERSION_URL CA_BUNDLE`.
   This verifies manifest equality, every local hash, Windows signatures against
   the supplied trust bundle and the full public downloads. It also requires each
   Windows install/update pair and extracts the actual client for a hash comparison,
   including legacy manifests without payload metadata. Failure stops release
   approval; the script never switches the production configuration.
4. Deploy API + installer UI together, then set the matching `LatestAgentVersion`
   and `AgentArtifactBaseURL` together using the existing deployment procedure.
5. Smoke-test manual and scripted installation and updates on disposable agents.

Keep released directories available for previously issued scripts. Rollback
changes the configured release, not the contents of old URLs. This gate verifies
trust-chain validity, not a pinned publisher identity; use the organization's
approved signing/trust policy when releasing.

## Existing qdt10 scripts

After verifying the signed versioned executable, create a relative compatibility
symlink **inside the existing qdt10 directory**, only if the target alias does not
exist: `qdt-rmm-agent-windows-amd64.exe` →
`qdt-rmm-agent-2.11.1-qdt10-windows-amd64.exe`. Verify its public HTTP download and
hash. Do not point this alias at a different release or at the Inno update package.
This repair does not extend an expired enrollment token. No alias was installed
by this source change.
