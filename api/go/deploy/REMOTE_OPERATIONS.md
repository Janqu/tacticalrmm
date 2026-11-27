# Remote support enhancement — 2026-10-22

Source changes across tacticalrmm/api/go, rmmagent and tacticalrmm-web. Not deployed.

## User-visible behavior

- Every new session/reconnect runs authenticated `GET /agents/:agent_id/remote-control/preflight/?desktop_mode=auto|user|private` before requesting a fresh single-use ticket. It reports reachability, desktop backend, bounded diagnostics, supported modes, active sessions and current rights.
- Linux explicitly selects the supported user desktop or a private maintenance session. User mode never silently falls back to a private desktop. The actual selected backend/mode comes back with `ready`.
- Existing Windows reconnect stays bounded and checks the selected user's identity. An agent still restarting consumes another bounded retry; authorization failures stop reconnect. Existing adaptive frame quality, RTT/FPS diagnostics and pressed-key cleanup are retained.
- Older reachable non-Linux agents without preflight support require an explicit manual bypass. Other preflight failures cannot be bypassed; explicit Linux modes require an updated agent.
- Session audit entries correlate session ID, duration and termination reason. Clipboard contents and keyboard text are not logged.

## Permissions

`can_use_mesh` remains the master desktop-view/file-read permission. New nullable role refinements `can_remote_input` and `can_remote_clipboard` default to legacy true; an explicit false restricts native remote input or clipboard. Neither grants access without `can_use_mesh`. Superusers retain existing behavior.

The API enforces every input/shortcut/clipboard action. Canonical release-all input remains permitted for cleanup. Ongoing sessions revalidate every 30 seconds and terminate if initially granted rights are revoked. New rights are shown by preflight and respected by the browser.

VNC requires both refinements because its protocol would bypass filtering. RDP requires input; clipboard was already disabled there. MeshCentral link/cookie issuance is blocked for restricted roles, and the updated mesh synchronizer removes incompatible direct grants. Previously issued external sessions/tokens require external synchronization/termination; this is not instant global revocation. Terminal/script/file-write access remains governed by its existing separate permissions.

## File transfers

- Upload start advertises `supports_retry` and `checksums`. Modern clients hash each bounded block with WebCrypto; API and agent validate it and confirm its digest.
- Only the exact most recent block can be replayed without writing/hashing twice. Browser retries transient failures at most twice and never retries authorization failures or an uncertain finish. This is recovery from short interruptions, not durable resume after browser/agent restart.
- Upload expiration tracks inactivity; active transfers no longer expire solely because ten minutes elapsed since start. Final publication still uses the existing no-overwrite operation. Completion returns the calculated SHA-256 digest.
- Downloads use the existing single-use, user/agent-bound streaming ticket rather than the small preview endpoint. API validates per-block hashes and a size/mtime snapshot when advertised. Missing legacy metadata is tolerated; malformed advertised metadata is rejected. Browser downloads still use a Blob and consume memory proportional to file size.
- Progress, retry status, cancellation and checksum outcome are exposed in the existing file browser. Upload UI obeys file-write rights; server authorization is unchanged.

## Deployment order

1. Back up and apply `048_remote_permissions.sql` before creating/updating roles. Reapplying it does not reset explicit restrictions. New-install compose and upgrade-database include it. Reads tolerate missing columns, but role writes require the migration.
2. Deploy the Go API and updated mesh-sync worker together with the frontend. In mixed legacy deployments, route preflight, remote sessions, role CRUD and file transfer routes to the updated Go API; do not assume generic `/api/v3/` already does so.
3. Publish a complete verified agent release using AGENT_RELEASES.md, then update a designated pilot. Do not relabel or overwrite previously published artifacts.
4. Confirm preflight, restricted view/input/clipboard behavior and file transfers on the pilot. Recheck external MeshCentral grants before treating restrictions as effective there.
5. Verify real Windows login/UAC/user-switch behavior and Linux sessions before fleet rollout. The retained old agent release remains the binary rollback; nullable columns may remain in place. Rolling back to an API/worker that ignores the refinements also removes their enforcement.

## Remaining platform limits

Linux user mode currently uses the existing supported Wayland backend (wlroots). GNOME/KDE portal integration and attaching arbitrary existing X11 desktops are not implemented. Private XFCE is a separate administrative session, with the existing temporary-home lifecycle. macOS screen-control backend is unchanged.

Physical WOL, actual desktop/UAC transitions, long-running network-loss scenarios and production rollout require a pilot machine. No customer device has been updated by these changes.

## Validation

- Targeted API, account, Mesh permission and upgrade tests passed with the Go race detector. Linux amd64 API and mesh-sync builds passed.
- Frontend: 71 remote/file-transfer tests, TypeScript checking and production build passed. Build output: `/tmp/tacticalrmm-remote-web-final`.
- Agent remote, clipboard, capture, file-transfer and MessagePack wire-contract tests passed with the race detector. Linux and Windows test binaries cross-compiled. A separate Linux execution attempt did not complete and is not counted as passed; its temporary server directory was removed.
- PostgreSQL migration integration tests were skipped because no test database was available. Browser interaction and real client sessions have not been verified.
- Local Go checks used `/tmp/wol-go-overlay.json` to work around a damaged installed standard-library source file; the installed toolchain was not modified.
