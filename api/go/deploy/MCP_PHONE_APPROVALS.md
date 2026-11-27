# MCP phone approvals

Connect an OAuth client to `https://mcp.q-dt.de/mcp`. Sign in to
`https://rmm.q-dt.de/mcp/approvals` on the phone and pair that browser with the
current RMM password and TOTP code. Pairing a new browser revokes the previous
browser and invalidates its pending and approved requests.

Immediate tool calls, including reads, get a request reference. Compare the reference,
client, tool and arguments on the phone, then approve or decline. On approval,
repeat the identical tool call on the same OAuth connection. One execution
attempt is allowed before the request's three-minute deadline. The identifier
in the phone view changes for a fresh request. The page refreshes while open.

Only the configured owner can pair, approve or use that dedicated MCP endpoint.
Phone approvals use the host-only browser cookie and an authenticated RMM
session. The existing tool allowlist, role and site checks still apply. Redis
stores temporary approval state and drops the argument text when a decision is
recorded.

A new request sends one FCM push (tool and client name, no arguments) to the
owner's registered app devices; tapping it opens the approval list. Repeating a
pending call does not push again. Each call waits up to 15 seconds for the
decision and runs directly when approved in time. Since 2026-11-25 production runs
`/opt/rmm-go-trial/qdt-mcp-push-20261125-r3` via the drop-in
`rmm-mcp-ipv6.service.d/zzzzzzzz-mcp-push.conf`, which loads
`/etc/rmm-mcp-push.env` (`QDT_PUSH_DELIVERIES_ENABLED=true`,
`QDT_FIREBASE_CREDENTIALS_FILE=/etc/qdt-firebase-rmm.json`, Firebase project
`rmm-qdt`). The key file must be readable by group `www-data`, the unit's group.
`008_push_delivery_queue.sql` is applied. Background workers stay disabled here,
so alert pushes are not delivered by this service.

Approval pushes also go directly to APNs without Firebase. The paired app posts
its APNs token to `/accounts/mcp-approvals/apns-token/` (pairing cookie
required); Redis keeps it under `qdt:mcp:phone:{<owner>}:apns-token` for 90
days. `/etc/rmm-mcp-push.env` sets `QDT_APNS_KEY_FILE=/etc/qdt-apns-rmm.p8`
(group `www-data`), `QDT_APNS_KEY_ID=VVJ4K8TT7Z`, `QDT_APNS_TEAM_ID=9N49DX4T3L`
and `QDT_APNS_TOPIC=computer.qdt.rmm`. Without `QDT_APNS_PRODUCTION=true` it uses
the sandbox gateway that development-signed builds need. The FCM path is still
configured but Firebase rejects its APNs credential. The r2 environment copy is
`/root/rmm-mcp-push.env.r2`. Rollback: remove the drop-in,
`systemctl daemon-reload`, restart `rmm-mcp-ipv6`.

Production uses `QDT_MCP_PHONE_URL` and `QDT_MCP_PHONE_USER_ID` in
`/etc/rmm-mcp-phone.env`, loaded by `rmm-mcp-ipv6.service`. The MCP CORS origins
include the RMM UI and the MCP consent host. Nginx proxies
`/accounts/mcp-approvals/` to the dedicated service on `127.0.0.1:18090`.
The reusable Caddy template still uses IP-only access by default. The deployed
configuration requires OAuth from all networks and keeps the legacy setup
script restricted to the previous IP. Apply the ingress change only after
starting and verifying the phone gate.

The previous Caddy, Nginx and systemd files are in
`/var/backups/qdt-mcp-phone-20261124-r2/`. For rollback, restore the previous
Caddy files and reload Caddy before restoring the previous API binary and service.
This reinstates the IP restriction before the old MCP can accept calls.

## Scheduled Flow starts

Use `schedule_flow_run` with the published manual Flow, one assigned Windows agent and an RFC 3339 timestamp. The server stages a request; the paired browser can approve it from the due time until 15 minutes later. Approval enqueues at most one run on the pinned published version. The review page also shows the result and any internal ticket number. A ticket branch must depend on `confirmed_problem eq true`; stopped and paused services qualify, while query errors and missing replies do not.

The production build applies `082_mcp_flow_approval.sql`. Only `schedule_flow_run` was added to the MCP write allowlist. Rollback removes the `zzzzzzz-mcp-flow-approval.conf` drop-ins for `rmm-mcp-ipv6` and `rmm-service-desk`, restores the saved frontend configuration under `/var/backups/qdt-mcp-flows-20261124`, then reloads systemd and Nginx and restarts those services. Keep the additive approval table.

## Public endpoint limits

The MCP transport allows 180 requests per minute per source IPv4 or IPv6 /64, and 240 per minute per authenticated account. The OAuth endpoints allow 120 per minute per source. Dynamic registration also permits 12 per source and 300 total per hour. Phone routes allow 150 per source and 120 per account per minute, with 24 decisions per account per minute. A limit returns HTTP 429 with Retry-After. Login and reauthentication use the existing Redis limiter. Caddy caps the MCP protocol body at 64 KiB and Nginx caps approval requests at 4 KiB. The MCP counters are local to the dedicated process and reset on restart.

Production backups for the limiter change are under `/var/backups/qdt-mcp-limits-20261125/`. The 2026-11-25 dependency fixes are Go 1.27.4, Brotli 1.2.7 and Compress 1.20.2.

## KI-Chat für die App (2026-11-25, r5)

- `/core/ai-chat/` (inkl. `sessions/`) leitet nginx (`location ^~ /core/ai-chat/`, Header `X-QDT-API: go-ai-chat`, 200 s Timeout) an `rmm-mcp-ipv6` (Binary `qdt-mcp-push-20261125-r5`) statt an die Haupt-API.
- Rollenbindung: `QDT_AI_CHAT_ROLE_IDS=1` (Rolle GF) in `/etc/rmm-mcp-push.env`. Leer = alte Regel (`can_list_agents`). Gesetzt gilt sie auch für User-Superuser.
- `core_coresettings.ai_chat_enabled = true`, Anbieter weiter MiniMax.
- Rückbau: nginx-Sicherung `/root/rmm.conf.before-ai-chat-*` zurückkopieren, `nginx -t && systemctl reload nginx`; Drop-in auf `-r4` zurückstellen; ggf. `ai_chat_enabled = false`.

## Zeitfenster für eine Verbindung

Der Inhaber kann eine offene Anfrage mit „10 Min. alles zulassen" freigeben. Danach laufen alle Tool-Aufrufe derselben OAuth-Verbindung zehn Minuten ohne Einzelprüfung durch; `schedule_flow_run` und die Flow-Freigaben bleiben ausgenommen. Es gibt nur ein Zeitfenster je Inhaber (`qdt:mcp:phone:{<owner-id>}:trust`), es ist an das gekoppelte Gerät gebunden und endet beim Neukoppeln, per „Jetzt beenden" in der App (`DELETE /accounts/mcp-approvals/trust/`) oder durch Löschen des Schlüssels. Bei Signaturpflicht signiert das Gerät die Art `trust` statt `tool`. Jeder durchgelassene Aufruf steht als „Im Zeitfenster" im Verlauf und als `MCP phone trusted call` im Dienstprotokoll.
