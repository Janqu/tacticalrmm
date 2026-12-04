# Ticket attachments, device diagnosis and virus scanning

Branch `feat/rmm-diag-attachments`. Nothing here is deployed.

## What changes

- Customers (portal contact or QDT Hilfe device session) can attach files and the
  device diagnosis to a ticket: `POST /service_desk/portal/tickets/<id>/attachments/?kind=file|diagnosis&name=<file>`,
  raw body, `Idempotency-Key: <uuid>`. Device, site and customer always come from
  the session; ticket visibility is `portalVisible` (company contacts see device
  tickets of their company, a device only its own tickets).
- Lists/downloads: `GET …/attachments/` and `…/attachments/<file>/` for the portal,
  `GET /service_desk/tickets/<id>/attachments/[<file>/]` for technicians. The old
  `screenshots/` paths keep returning screenshots only, so older Hilfe apps work.
- Every attachment is scanned with ClamAV (clamd `INSTREAM`) before it is offered.

### Limits

| | |
|---|---|
| File | 1 byte – 25 MiB |
| Device diagnosis | JSON object, `.json`, ≤ 2 MiB |
| Per ticket | 50 files/diagnoses, together ≤ 100 MiB (screenshots: 20 × 5 MiB, unchanged) |
| Hilfe app per send | 10 files, ≤ 25 MiB each, ≤ 50 MiB together |
| Rate | existing portal write limit, 30 requests/min per IP |

Blocked extensions (anywhere in the name, so `rechnung.pdf.exe` and `a.exe.txt`
are refused; send them as ZIP): `exe com scr pif cpl msi msp mst dll sys drv ocx
bat cmd ps1 psm1 psd1 ps1xml vbs vbe js jse wsf wsh wsc hta lnk url scf reg inf jar
msc gadget application appref-ms msix msixbundle appx appxbundle iso img vhd vhdx
sh command app dmg pkg chm`. HTML, SVG, XML and JavaScript are served as
`application/octet-stream`; every download is `Content-Disposition: attachment`,
`nosniff`, `CSP: sandbox`.

### Scan states and who may download

| `scan_status` | Contact / device | Technician |
|---|---|---|
| `clean` | yes, badge "geprüft" | yes |
| `infected` | never (403 "Virus gefunden: …") | never |
| `pending` | 409, retry later | 409 |
| `unscanned` / `too_large` | no (409); screenshots yes | only with `?unscanned=1` after "Trotzdem herunterladen", audited |

Screenshots are the one exception for unscanned files: the API fully decodes them
as PNG/JPEG on upload, they are served as images with `nosniff`, and this keeps
existing screenshots usable while no scanner is configured.

Uploads are scanned inside the request, so the uploader sees the verdict at once.
If clamd is unreachable the file is stored as `unscanned` and
`RunAttachmentScanner` (in `service-desk` and, with workers enabled, `api`)
retries with backoff (2, 4, … 32 min, 6 attempts). Rows written by an older
binary (`pending`) are scanned by the same worker. Infected files add a public
ticket comment "Virus gefunden: <Signatur> in Anhang <Name>…" and an audit entry
(`action=virus_found`, user `virenscanner`).

Also scanned with the same function:

- Messenger media (WhatsApp/Telegram/Twilio) on technician upload (infected →
  422) and on every technician download (infected → 403, unscanned needs
  `?unscanned=1`).
- Remote-control file transfer ("Dateien" in Fernsteuerung), see below.

## Configuration

| Variable | Default | |
|---|---|---|
| `QDT_CLAMD_ADDR` | unset = no scanning | `unix:/run/clamav/clamd.ctl`, `/path/to/socket`, `tcp:10.0.0.5:3310` or `10.0.0.5:3310` |
| `QDT_CLAMD_MAX_BYTES` | `26214400` | keep ≤ clamd `StreamMaxLength` |
| `QDT_CLAMD_TIMEOUT` | `60s` | per file |

Set them for both `rmm-service-desk.service` (portal and Hilfe app) and the main
API. An invalid value stops the service at start.

clamd settings: `StreamMaxLength 26M`, `MaxFileSize 26M`, `MaxScanSize 100M`,
`ConcurrentDatabaseReload no` (halves the memory peak during signature updates),
`TCPAddr` only on a private interface if TCP is used.

### Sizing and where to run clamd

The RMM server disk is at 96 %. clamd needs:

- RAM: about 1.2–1.6 GB resident with the official signatures; up to twice that
  during reloads unless `ConcurrentDatabaseReload no`.
- Disk: about 400 MB for `/var/lib/clamav` (main, daily, bytecode); freshclam
  needs the same again temporarily while downloading. Plan 1 GB.
- CPU: a 25 MiB file takes about 1–3 s.

Recommended: run clamd (+ freshclam) on another host in the private network or
behind WireGuard, set `QDT_CLAMD_ADDR=tcp:<private-ip>:3310`, and allow port 3310
only from the RMM server. INSTREAM is unencrypted: do not cross the internet
without a tunnel. Running it on the RMM server needs the disk freed first.

Attachments themselves are stored in PostgreSQL (`bytea`), as screenshots are
today: up to 100 MiB per ticket. Watch database growth on that disk.

## Deploy order

1. Optional: clamd host, freshclam, firewall; test with `clamdscan` or
   `printf 'zPING\0' | nc <host> 3310` (answer `PONG`).
2. Migration `102_service_attachments.sql` as table owner (upgrade runner and
   `compose.yaml` include it). Idempotent and additive: drops the old 5 MiB/image
   CHECKs, adds `kind`, `scan_status`, `scan_signature`, `scan_attempts`,
   `scanned_at`, new CHECKs (≤ 25 MiB, kind, status) and a queue index. Existing
   screenshots become `kind=screenshot`, `pending` and are scanned by the worker.
3. Grants for the API role (manual production setups):
   `GRANT UPDATE (scan_status, scan_signature, scan_attempts, scanned_at) ON go_service_portal_screenshot TO cetvwjar;`
   (SELECT/INSERT and the sequence grant already exist since 067.)
4. Binaries `service-desk` and `api` with the `QDT_CLAMD_*` environment.
   `service-desk` now allows 26 MiB bodies only on the attachment upload route
   (11 MiB elsewhere) and reads requests for up to 120 s.
5. nginx: the portal locations proxied to `127.0.0.1:18085` currently have
   `client_max_body_size 7m`. Add for both `api.q-dt.de` and the portal host:
   ```
   location ~ ^/service_desk/portal/tickets/[0-9]+/attachments/$ {
       proxy_pass http://127.0.0.1:18085;
       client_max_body_size 26m;
       client_body_timeout 120s;
       proxy_read_timeout 120s;
       proxy_request_buffering off;
       # plus the usual proxy_set_header lines
   }
   ```
6. Web (`feat/web-diag`): technician view and portal list.
7. QDT Hilfe app (`feat/support-diag-attachments`).

Rollback: the old binaries ignore the new columns, but they list and serve every
row of the table as a screenshot, including files and infected files. Before
rolling the API back, either keep the new binary or block
`/service_desk/*/attachments/` in nginx and run
`DELETE FROM go_service_portal_screenshot WHERE kind<>'screenshot' AND scan_status<>'clean'`
after a backup.

## Remote-control file transfer

The "Dateien" panel does go through the API (chunks via NATS to the agent), so
it uses the same scanner:

- Downloads up to `QDT_CLAMD_MAX_BYTES` are read completely, scanned and only
  then sent; infected → 403 and audit (`object_type=agent`, `virus_found`).
- Uploads up to the limit are buffered in memory (at most 4 at a time) and
  scanned on "finish"; infected → the API sends `file_write_abort`, so the agent
  discards the staged file, 403 and audit.
- Larger files, resumed/interrupted uploads and transfers while 4 are buffered
  pass unscanned with `X-QDT-Scan: too_large` (downloads); there is no prompt.

## Tests

`go test -race ./internal/avscan` (fake clamd over TCP and unix socket, EICAR in
a split chunk, size limits, timeouts). `TRMM_SERVICE_DESK_TEST_DSN=<disposable
PostgreSQL> go test -race ./internal/httpapi -run '^TestService|Attachment|Upload'`
covers uploads, permissions (contact, other company, device A/B), limits,
blocked types, the scan gate, EICAR, the worker and messenger media.
