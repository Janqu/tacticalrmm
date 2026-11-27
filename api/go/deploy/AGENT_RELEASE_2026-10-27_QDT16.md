# qdt16 production release — 2026-10-27

The user explicitly authorized fleet-wide qdt16 publication, the corrected desktop API routing and update delivery verification. The existing signed ADM1NPL4C3 pilot client is the Windows client in this release; it was not rebuilt or substituted during publication.

## Artifacts and verification

Immutable public release: `https://rmm.q-dt.de/rmm-custom/agents/9f24dbafb6e6/2.11.1-qdt16/manifest.json`.

| Artifact | SHA-256 |
| --- | --- |
| Windows amd64 client | `4098bf4575962870b5a9adab76bfa15721bb540a34cfc99ba28c425ccc77127c` |
| Windows amd64 Inno update | `3af169a31948c32ee22cbab288f716c985714dfa9932c04fae61839c6a3b12a3` |
| Linux amd64 | `92c003a1160fb802192f98a2a6b62f325b39e3bace68ea369bfb0a54e21cbc3a` |
| Linux arm64 | `133322f7d9dba199ca84754c5c07a2818d5b145786b8de77a3689ee2707fef2d` |
| macOS amd64 | `920557f5d46fb0eaf9d89ca15913c165cf8a9682d15e4d5648a49c000773f12b` |
| macOS arm64 | `72231c9fd5028b4e8a54f23fe4a2e611dfc93361f87db5bc86b843c79b3c38c1` |

Windows client and updater have valid QDT Authenticode signatures, timestamps and revocation checks. The user signed the new updater through a local `-askpass` script; no PIN was requested in chat or stored by that script. Inno Setup 6.3.3 compiled the existing shared template without an optional display driver. The existing release gate verified the public manifest, all six complete public downloads, signing chains and the byte-identical extracted Windows client.

Linux and macOS were built from a frozen local source copy, with Go 1.27.1, CGO disabled, `-mod=readonly`, `-trimpath` and `-X main.version=2.11.1-qdt16`. Both Mac files were signed with the existing Developer ID Application identity, hardened runtime and Apple timestamps, and passed strict codesign verification. Linux amd64 and macOS arm64 version commands reported qdt16. macOS notarization remains unchanged from qdt15: not performed. Windows 386 and FreeBSD remain outside the published matrix; none of the inventoried Windows agents use 386.

Targeted agent remote/update/file-transfer race tests passed. API remote regression tests passed with race detection, including denied input/clipboard/shortcuts, relay, session selection, revocation and end audit. Upload CORS preflight regression passed. Local test sockets and certificate revocation/network checks required execution outside the filesystem/network sandbox; those checks then passed.

Build, verification and dispatch evidence is retained on the server in `/var/tmp/qdt16-release-20261027`. The source snapshot and its hashes are local in `/tmp/qdt16-release-20261027`.

## Production channel and desktop route

`/etc/rmm-go-trial-agent-release.env` now sets both `LATEST_AGENT_VER=2.11.1-qdt16` and the matching versioned artifact URL. Existing Easy Setup settings were preserved. Both API services were restarted to load the channel; their binaries were not replaced. The update and resolver service overrides already load this same file after the old jobs environment.

The former device-only nginx pilot location now matches all bounded agent IDs, ahead of the general `/ws/` location:

```nginx
location ~ ^/(agents/[A-Za-z0-9_-]+/remote-control/session/|ws/agent/[A-Za-z0-9_-]+/remote-control/) {
    proxy_pass http://127.0.0.1:18084;
    # Existing WebSocket upgrade, forwarding and timeout directives retained.
}
```

Ticket creation/deletion and desktop WebSocket therefore share the current scoped API process. Other WebSockets remain on their existing route. Preflight and upload CORS repairs remain intact. `nginx -t` passed. Multiple agent IDs returned the global route marker on public preflight and rejected unauthenticated ticket POSTs with 401. The authenticated update endpoint accepted an empty batch. ADM1NPL4C3 connected through the global route and rendered 1920×1080; the smoke session was explicitly ended. Visual evidence: `/tmp/qdt16-global-remote-ok.png`.

Current API hashes remain:

- Scoped API: `623005eabd50a3cc7ee4ea72119ad4d6f5509d564833ef3329af709fe7bb4cd6`.
- Primary API: `edf7b09fb9bfd1ff52aa0ec48e89ecdb543d01fa3a5478bd5e39b110690a71a9`.
- Update/resolver jobs: `c2878a5571de2a10590911a94d4d009596fafc7afdcbb2d471aebb6b5890fc2b`.

Backup `/var/backups/qdt16-release-20261027` contains the previous channel environment, pre-global nginx configuration and a private baseline of all 628 agent records. To roll back the channel, restore the saved environment and restart both API services. This does not downgrade already updated devices. To roll back only global desktop routing, narrow this one location back to the previous ADM1NPL4C3 pilot expression and validate/reload nginx. Never split ticket creation from its WebSocket process, or overwrite subsequent unrelated nginx changes with an entire old configuration.

## Delivery audit

The first actual automatic-update run selected 627 older records, found 135 due, received 134 agent acknowledgements, recorded one uncertain delivery and zero definite dispatch failures. The original pilot was already qdt16. The ordinary resolver then completed actions only after an exact qdt16 version and fresh post-dispatch heartbeat.

At 23:48 CET, 133 agents reported qdt16: 90 Windows, 42 Linux and one macOS. Of the 135 newly dispatched updates, 132 had been reconciled complete; three remained pending. The one uncertain acknowledgement did not prevent the batch from continuing. OW-Gercek-25 subsequently confirmed qdt16 without forced reinstallation.

Remaining dispatched devices at this checkpoint: QDT-Test, QDT-MINT and pve02. Agent pings failed. The three Linux records have no Mesh node ID. QDT-Test's existing SSH tunnel was closed, pve02's known SSH endpoint timed out, and QDT-MINT's SSH service rejected the available management keys. The user explicitly approved its first SSH host-key trust, pinned only in this run's temporary file, then reported locally restarting the QDT-MINT service. It still had no subsequent heartbeat. The inventoried user account also rejected the two existing management keys; no passwords were guessed, no SSH policy changed and no new authorized key installed. These three installations remain unconfirmed and their actions remain pending.

Frontend download logs show complete HTTP200 Linux amd64 responses of 26,185,835 bytes at both unresolved sites' public addresses (two responses per site). This establishes delivery to those sites, not a successful service restart on each individual device behind NAT. No agent or Mesh access was available to inspect the three devices' local startup logs. Installed-file checks elsewhere confirm the published Linux and Mac binaries work on real updated agents.

The other 483 older records are not currently due; this includes disconnected/previous identities rather than 483 demonstrated failed installations. Seven Windows records are outside the existing supported build guard and two FreeBSD records have no published package. No inventory was deleted, no compatibility guard bypassed and no unsupported binary forced onto those devices.

The existing hourly automatic-update timer and 100-second reconciliation timer remain enabled. A final dry run found no additional currently due agents. Offline compatible agents are reconsidered by the regular job after reconnection; an old pending action can be reused/retargeted subject to the existing 30-minute retry delay. The full per-device CSV and summary are retained with the server evidence and in the local release directory. The running Linux spot-check matched its installed binary to the published amd64 SHA-256. The Mac spot-check matched `/opt/tacticalagent/tacticalagent` to the published arm64 SHA-256 and passed strict codesign verification on the actual updated device. The temporary, resource-limited Inno build container was removed after verification; mounted artifacts and logs were retained.

Multi-monitor hardware and an actual UAC consent dialog remain unverified as documented in the pilot report. Fleet publication does not turn those limited tests into full hardware coverage.
