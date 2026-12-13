# Agent release contract

Installer, manual updates and scheduled updates use the existing versioned
`manifest.json` (`version`, `artifacts[].file`, `artifacts[].sha256`, optional
`artifacts[].signature`, see "Signed agent updates").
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

## Signed agent updates (Ed25519)

SHA-256 alone only proves that the binary matches the manifest, and both come
from the same origin. Agents built with an embedded public key additionally
require an Ed25519 signature made with a key that never touches the server.

Signed message (UTF-8, every line terminated by `\n`, no other whitespace):

```text
qdt-agent-update-v1
VERSION            e.g. 2.11.1-qdt22
GOOS               linux | darwin | freebsd | windows
GOARCH             amd64 | arm64 | 386
SHA256             64 lowercase hex characters of the update file
FILE               qdt-rmm-agent-linux-amd64 / tacticalagent-vVERSION-windows-ARCH.exe
```

The signature is stored as base64 in `artifacts[].signature` of `manifest.json`
for each update artifact (Linux/macOS/FreeBSD executables and the Windows Inno
packages; installer executables are not signed this way). The API passes it
unchanged as `signature` in the `agentupdate` message (manual update,
scheduled update, rollout). An unsigned manifest entry yields an empty field.
The agent hashes the downloaded file itself, takes GOOS/GOARCH from its own
binary and verifies before replacing itself (Unix) or starting the Inno package
(Windows).

Agent behaviour:

- No key embedded: legacy SHA-256-only update, logs a warning.
- Key embedded: missing, malformed or invalid signature rejects the update.

### Key handling

Generate the key once on the offline release machine, never on the RMM server:

```sh
go run ./api/go/cmd/sign-agent-update keygen -out /secure/qdt-agent-update.key
```

The private key file is created with mode 0600 and never overwritten. Back it
up offline; losing it means agents can only move to a new key through a release
signed with the old one. The printed public key is not secret; keep it with the
release configuration. Several keys (rotation) are comma-separated.

### First signed build (transition)

1. Build the next release with the public key embedded:
   `QDT_AGENT_UPDATE_PUBKEYS=<base64-public-key> go run ./api/go/cmd/build-agents/main.go --release-version ...`
   (build-agents rejects malformed keys, because a wrong key would block every
   later update.)
2. Sign it (step below) and publish as usual. Agents still running an unsigned
   build install it through the old SHA-256-only path.
3. From then on every agent on that build refuses unsigned or tampered updates;
   all later releases must be signed and keep the key in `QDT_AGENT_UPDATE_PUBKEYS`.

build-agents stops when `QDT_AGENT_UPDATE_PUBKEYS` is empty: such agents would accept
any update whose SHA-256 matches the manifest. Only a local test build may skip the key,
and only explicitly with `QDT_AGENT_UPDATE_ALLOW_UNSIGNED=1`. Never publish such a build.

### Every release

After build-agents and before upload/`verify-agent-release.sh`:

```sh
go run ./api/go/cmd/sign-agent-update sign \
  -key /secure/qdt-agent-update.key -release /secure/qdt-releases/VERSION
```

The tool re-hashes every update file, refuses entries whose manifest hash does
not match the file, adds `signature` and rewrites `manifest.json`. Then upload
the directory including the signed manifest.

Limits: the signature binds version, platform, architecture, file and hash; it
does not stop the server from offering an older signed release (downgrade).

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
   the manifest. Do not label an unsigned file as verified. Then sign the
   update artifacts with `sign-agent-update sign` (see above).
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
