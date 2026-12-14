# Ticket attachments, device diagnosis and virus scanning

Branches `feat/rmm-diag-attachments` and `feat/rmm-attach-s3` (encrypted S3
storage, see "Storage: encrypted objects in S3"). Nothing here is deployed.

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

The RMM server disk was at 96 % and has since been enlarged (159 GB free on 2026-12-04). clamd needs:

- RAM: about 1.2–1.6 GB resident with the official signatures; up to twice that
  during reloads unless `ConcurrentDatabaseReload no`.
- Disk: about 400 MB for `/var/lib/clamav` (main, daily, bytecode); freshclam
  needs the same again temporarily while downloading. Plan 1 GB.
- CPU: a 25 MiB file takes about 1–3 s.

Recommended: run clamd (+ freshclam) on another host in the private network or
behind WireGuard, set `QDT_CLAMD_ADDR=tcp:<private-ip>:3310`, and allow port 3310
only from the RMM server. INSTREAM is unencrypted: do not cross the internet
without a tunnel. Running it on the RMM server is possible now that the disk is larger.

Without S3 configuration attachments stay in PostgreSQL (`bytea`), up to
100 MiB per ticket. With S3 they leave the database, see below.

## Storage: encrypted objects in S3

Ticket files, device diagnoses and screenshots (`go_service_portal_screenshot`)
are stored as encrypted objects when `QDT_ATTACHMENT_S3_*` is set. Messenger media
(`go_service_channel_file`, WhatsApp/Telegram/Twilio) stay in PostgreSQL for now.
They are written in four places, among them a cache filled on download, a 24-hour
draft cleanup in SQL and an unauthenticated Twilio fetch URL, so moving them is
not a small change.

### How it works

- Order on upload: ClamAV scan on the plaintext in memory → reserve the row
  (`storage='uploading'`, hidden everywhere) → encrypt in the RMM process →
  upload → mark the row `s3` and write the ticket comment/audit in one
  transaction. If the upload fails, object and reservation are removed and the
  client gets 503 (it retries with the same `Idempotency-Key`). If the process
  dies in between, the janitor removes the reservation and the object after an hour.
- Infected files are never uploaded; they stay blocked in PostgreSQL as before.
- Encryption (`internal/attachcrypt`): a random 256-bit data key per object,
  AES-256-GCM in 64 KiB chunks with an authenticated header (no reordering or
  truncation). Object key and row id are authenticated data of every chunk and
  of the wrapped data key, so objects or wrapped keys cannot be swapped between
  rows. The data key is wrapped with the master key (`QDT_ATTACHMENT_KEY`); the
  row stores only `key_id` (derived from the master key) and `enc_key`.
- Object keys: `<prefix>/attachments/<32 random hex>`. No file, customer, site
  or ticket names; the file name stays in PostgreSQL.
- Downloads: fetch, decrypt and verify every chunk, then serve (at most 25 MiB
  in memory). A failed check returns 502 and is logged with the file id only;
  unverified bytes are never sent. Permission checks and the scan gate are unchanged.
- Background rescans (`RunAttachmentScanner`) fetch and decrypt the same way.
- Janitor (every 15 min in `service-desk` and, with workers, `api`): deletes
  reservations older than one hour and objects below `<prefix>/attachments/`
  that are older than one hour and referenced by no row. That covers deleted
  tickets (rows go by `ON DELETE CASCADE`). There is no delete endpoint for
  single attachments. Objects that do not have our key form are never touched.
  **The prefix must belong to this RMM installation alone**: a staging system
  with the same bucket and prefix would see the production objects as orphans.
- Limits unchanged: 25 MiB per file, 50 files / 100 MiB per ticket, 20
  screenshots. They are now counted from the `size` column, not the database size.
- Fallback: without `QDT_ATTACHMENT_S3_*` everything stays in PostgreSQL
  (`storage='db'`). The location is per row, so mixed tables work. Rows with
  `storage='s3'` need the S3 configuration and the key; without them their
  download answers 503.

### Configuration

Env file on the server: **`/etc/rmm-service-desk-attachments.env`**, owner
`root`, mode `0600`. Template:
[`service-desk-attachments.env.example`](service-desk-attachments.env.example).
Both `rmm-service-desk.service` (portal, Hilfe app) **and the primary API**
(technician downloads, workers) must load the same file, or one of them cannot
read what the other stored:

```
# /etc/systemd/system/rmm-service-desk.service.d/attachments.conf
# and the same drop-in for the primary API unit
[Service]
EnvironmentFile=/etc/rmm-service-desk-attachments.env
```

| Variable | Default | |
|---|---|---|
| `QDT_ATTACHMENT_S3_ENDPOINT` | unset = PostgreSQL | `https://nbg1.your-objectstorage.com` |
| `QDT_ATTACHMENT_S3_REGION` | `us-east-1` | `nbg1` |
| `QDT_ATTACHMENT_S3_BUCKET` | | `rmm-tickets` |
| `QDT_ATTACHMENT_S3_PREFIX` | empty | e.g. `prod`; letters, digits, `. _ - /` |
| `QDT_ATTACHMENT_S3_PATH_STYLE` | `true` | `false` = virtual-hosted (`rmm-tickets.nbg1.your-objectstorage.com`) |
| `QDT_ATTACHMENT_S3_ACCESS_KEY` | | |
| `QDT_ATTACHMENT_S3_SECRET_KEY` or `_SECRET_KEY_FILE` | | |
| `QDT_ATTACHMENT_S3_SSE` | unset | optional `AES256` / `aws:kms` on top, if the provider supports it |
| `QDT_ATTACHMENT_KEY` or `QDT_ATTACHMENT_KEY_FILE` | | master key, base64 of 32 bytes |
| `QDT_ATTACHMENT_OLD_KEYS` or `_OLD_KEYS_FILE` | | earlier master keys, comma/line separated |

S3 without a master key, a malformed key, a bad endpoint or prefix stop the
service at start (the log names the variable, never its value). Keys, secrets
and S3 error bodies are never logged.

Hetzner example (bucket `rmm-tickets`, location nbg1):

```
QDT_ATTACHMENT_S3_ENDPOINT=https://nbg1.your-objectstorage.com
QDT_ATTACHMENT_S3_REGION=nbg1
QDT_ATTACHMENT_S3_BUCKET=rmm-tickets
QDT_ATTACHMENT_S3_PREFIX=prod
QDT_ATTACHMENT_S3_PATH_STYLE=false
QDT_ATTACHMENT_S3_ACCESS_KEY=<access key>
QDT_ATTACHMENT_S3_SECRET_KEY=<secret key>
QDT_ATTACHMENT_KEY=<output of openssl rand -base64 32>
```

The client signs with AWS SigV4 (checked against the AWS SDK signer in
development) and supports path-style and virtual-hosted addressing; Hetzner
accepts both.

### Master key

Generate it **on the server**, never in a chat, ticket or repository:

```
sudo sh -c 'umask 077; printf "QDT_ATTACHMENT_KEY=%s\n" "$(openssl rand -base64 32)" >> /etc/rmm-service-desk-attachments.env'
```

Then copy that line to an offline place (password manager or a sealed printout
in the safe), separately from database and bucket backups.

- **Without the master key all S3 attachments are lost.** Nobody, including
  the S3 provider, can decrypt them.
- **With the master key plus S3 read access (or a bucket copy) and the
  database rows (`object_key`, `key_id`, `enc_key`), every attachment can be
  read.** Keep the key away from the S3 credentials and the DB backups.
- Rotation: generate a new key, move the old value to `QDT_ATTACHMENT_OLD_KEYS`,
  restart both services. New objects use the new key, old ones stay readable.
  Do not remove an old key while rows still reference its id
  (`SELECT key_id, count(*) FROM go_service_portal_screenshot WHERE storage='s3' GROUP BY 1`).
  Re-encrypting old objects is not implemented.

### Bucket setup

1. Bucket only for this purpose, private, no public access, no CORS (only the
   server talks to S3).
2. Turn on versioning, plus a lifecycle rule that deletes noncurrent versions
   after e.g. 30 days and removes expired delete markers. Then a janitor
   mistake, a wrong prefix or a compromised server can be undone within 30 days.
   Check in the Hetzner console which of these the bucket offers; without
   versioning the bucket has no undo.
3. Least privilege. On AWS/MinIO/Ceph give the access key only this:
   ```json
   {"Version": "2012-10-17", "Statement": [
     {"Effect": "Allow", "Action": ["s3:GetObject", "s3:PutObject", "s3:DeleteObject"],
      "Resource": "arn:aws:s3:::rmm-tickets/prod/attachments/*"},
     {"Effect": "Allow", "Action": "s3:ListBucket", "Resource": "arn:aws:s3:::rmm-tickets",
      "Condition": {"StringLike": {"s3:prefix": "prod/attachments/*"}}}]}
   ```
   Hetzner S3 credentials are valid for every bucket of the Hetzner project.
   For the same separation, put `rmm-tickets` in its own Hetzner project with its
   own credentials, and do not reuse the backup credentials.

### Backup implications

- PostgreSQL backups now contain only names, sizes and wrapped data keys, not
  the files. A database restore without the bucket gives rows whose download
  answers 502. A bucket without the database cannot be mapped to tickets.
- Back up three things separately: the database (as before), the bucket (versioning
  and/or a copy to a second location) and the master key (offline, once and after
  every rotation).
- After a database restore to an older point in time, objects of newer rows
  have no row and the janitor deletes them after one hour. With versioning
  they can be restored from noncurrent versions for 30 days.
- Restoring the bucket to an older state makes newer rows answer 502 until
  their objects are restored.

### Moving existing attachments

`service-desk move-attachments-to-s3 [-dry-run] [-limit N]`, with the same
environment and `DATABASE_URL` as the service:

```
# EnvironmentFile/User as shown by: systemctl cat rmm-service-desk
sudo systemd-run --pipe --wait --collect -p User=<service user> \
  -p EnvironmentFile=<service env file with DATABASE_URL> \
  -p EnvironmentFile=/etc/rmm-service-desk-attachments.env \
  /opt/rmm-go-trial/service-desk-api move-attachments-to-s3 -dry-run
```

(Secrets stay in the env files and never appear on a command line.)

It moves one row per transaction (oldest first): upload the encrypted object,
then set `storage='s3'` and `data=NULL`. You can stop it at any time and run it
again; moved rows are skipped. Infected files stay in PostgreSQL. Afterwards
run `VACUUM (FULL) go_service_portal_screenshot;` in a quiet minute (it locks
the table briefly) to give the space back.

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
4. Migration `103_service_attachment_s3.sql` as table owner: `data` may be NULL,
   new columns `storage` (`db`/`uploading`/`s3`), `object_key`, `key_id`,
   `enc_key`, `size`, CHECK and indexes. Additive; existing rows become `db`.
   The API role needs DELETE (janitor) and UPDATE on `storage, object_key,
   key_id, enc_key, size, data`:
   `GRANT DELETE, UPDATE (storage, object_key, key_id, enc_key, size, data) ON go_service_portal_screenshot TO cetvwjar;`
   Apply it before the new binaries: without it their uploads and listings fail.
5. Bucket (above), `/etc/rmm-service-desk-attachments.env` with credentials and
   master key, master key copied offline, drop-ins for both units.
6. Binaries `service-desk` and `api` with the `QDT_CLAMD_*` environment and the
   attachment env file; restart both together. New uploads go to S3 from then on.
7. Check: upload a file in the portal, then
   `SELECT id, storage, size FROM go_service_portal_screenshot ORDER BY id DESC LIMIT 1;`
   (`s3`), and download it as technician and as contact.
8. `move-attachments-to-s3 -dry-run`, then without `-dry-run`, then `VACUUM (FULL)`.
   `service-desk` now allows 26 MiB bodies only on the attachment upload route
   (11 MiB elsewhere) and reads requests for up to 120 s.
9. nginx: the portal locations proxied to `127.0.0.1:18085` currently have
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
10. Web (`feat/web-diag`): technician view and portal list.
11. QDT Hilfe app (`feat/support-diag-attachments`).

Rollback after S3 rows exist: old binaries read `data`, which is NULL for S3
rows, and would serve empty files. Keep the new binary, or first move the rows
back (not implemented). Before migration 103 is applied the old notes apply:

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

`go test -race ./internal/attachcrypt` (round trip at chunk boundaries, tampering,
truncation, wrong key, rotation, swapped object key/row id, env parsing) and
`go test -race ./internal/httpapi -run 'AttachmentStore|LoadAttachmentStore'`
(in-memory S3, path-style and virtual-hosted, SSE header signed, list,
config errors without secrets). The Postgres test below also covers S3: upload
→ `storage='s3'` with ciphertext only → download equals plaintext, idempotent
retry, infected file never uploaded, swapped wrapped key refused, rescan
decrypts, S3 outage leaves nothing behind, janitor (grace period, orphans,
stale reservations, foreign keys untouched), move with dry run and rerun.

`go test -race ./internal/avscan` (fake clamd over TCP and unix socket, EICAR in
a split chunk, size limits, timeouts). `TRMM_SERVICE_DESK_TEST_DSN=<disposable
PostgreSQL> go test -race ./internal/httpapi -run '^TestService|Attachment|Upload'`
covers uploads, permissions (contact, other company, device A/B), limits,
blocked types, the scan gate, EICAR, the worker and messenger media.

## Technician attachments, contact details, related tickets (migration 104)

Branch `feat/rmm-ticketplus`. Additive; no existing response field changes.

- `POST /service_desk/tickets/<id>/attachments/?name=<file>` (raw body, `Idempotency-Key`):
  technician upload, same pipeline as the portal route (ClamAV first, `uploading`
  reservation, encrypted S3 via `attachcrypt` or PostgreSQL fallback, 25 MiB per file,
  50 files / 100 MiB per ticket shared with portal files). Permission: as commenting
  (`ticketWritePermission`). The row is `staff=true, internal=true` and announces nothing
  in the ticket (no comment, no version bump); an infected file gets an internal virus note.
- `DELETE /service_desk/tickets/<id>/attachments/<file>/`: removes the caller's own file
  while it has not been sent (`comment_id IS NULL`).
- `attachment_ids` on `POST …/comments/` and `POST …/reply/` link the caller's unsent,
  non-infected files to the new comment in the same transaction and set
  `internal = NOT comment.public`. Only portal replies may carry files; e-mail and
  messenger replies refuse them with 400 (they do not deliver files yet).
- Visibility: portal and Hilfe app (both set `service_contact`) list and download only
  `NOT internal` rows. The check `NOT staff OR internal OR comment_id IS NOT NULL` keeps an
  unsent technician file internal even if code forgets the flag.
- `PATCH /service_desk/contacts/<id>/` `{phone?, note?}` (`inventoryWritePermission`, site
  scope), last write wins, audited (phone before/after, note only `note_changed`).
  `GET /service_desk/contacts/` adds `phone`, `note`, `can_edit_contacts`. Portal `/me/`
  and all portal/Hilfe responses keep using `serviceContact` without these columns.
- `GET /service_desk/tickets/<id>/related/?before=<id>`: other tickets of the same
  requester or device in every site the caller may see, `id DESC`, 20 per page,
  `has_more`. Indexes `go_service_record_requester` / `go_service_record_agent`.
- Ticket detail: `device.status` (`online`/`offline`/`overdue`, the RMM's `agentStatus`)
  and `device.last_seen`, only where `device` is returned today (agent permission).
- Staff display names: `assignee_display_name` on records, `author_display_name` on staff
  comments and time entries, `display_name` on watchers, assignee choices, assignment users
  and the assignment test. "Vorname Nachname", username when both are empty. Portal
  projections are unchanged.

Deploy order

1. Backup. Apply `104_service_ticket_plus.sql` as `postgres` (table owner). One
   transaction; the two `CREATE INDEX` take a short SHARE lock on `go_service_record`
   (small table). Checks are `NOT VALID` (no table scan).
2. Grants (column-level UPDATE does not cover new columns; table INSERT/SELECT does):
   ```
   GRANT UPDATE (phone, note) ON go_service_contact TO cetvwjar;
   GRANT UPDATE (comment_id, internal) ON go_service_portal_screenshot TO cetvwjar;
   GRANT UPDATE (record_id) ON go_service_portal_screenshot TO cetvwjar;
   ```
   (`DELETE` on `go_service_portal_screenshot` exists since 103.) Merging tickets moves
   screenshots with `UPDATE … SET record_id`; without the `record_id` grant every merge
   fails with `permission denied for table go_service_portal_screenshot` (HTTP 500).
3. Restart **both** `service-desk` and `api` right after the migration, together: the
   new code inserts the new columns (needs 104), and old processes may answer one request
   per pooled connection with "cached plan must not change result type" for `SELECT p.*`
   on `go_service_contact` until restarted. Both binaries serve the portal routes; an old
   binary would list internal staff files to customers, so no technician upload may happen
   while an old binary still serves `/service_desk/portal/`.
4. nginx (below), then the web build (`feat/web-ticketplus`).

nginx: the staff upload needs the same large-body location as the portal route. Add on
the host that proxies the technician API (`api.q-dt.de`), to the same upstream as its
existing `/service_desk/` location (`127.0.0.1:18085` for the service-desk binary):
```
location ~ ^/service_desk/tickets/[0-9]+/attachments/$ {
    proxy_pass http://127.0.0.1:18085;
    client_max_body_size 26m;
    client_body_timeout 120s;
    proxy_read_timeout 120s;
    proxy_request_buffering off;
    # plus the usual proxy_set_header lines of the /service_desk/ location
}
```
The regex also matches GET on the listing, which is harmless. Without it uploads above
the default body limit fail with 413 from nginx.

Rollback: old binaries ignore the new columns but list every row to the portal,
including internal technician files. Before rolling back:
`DELETE FROM go_service_portal_screenshot WHERE internal` (after a backup) or keep the
new binaries.
