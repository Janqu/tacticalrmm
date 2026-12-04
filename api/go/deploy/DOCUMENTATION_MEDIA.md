# Documentation: videos, animated SVGs, drafts and folders

Branch `feat/rmm-docvideo` (backend), `feat/web-docvideo` (web). Migration
`108_documentation_video.sql`.

## What it does

- **Videos** (mp4, webm, mov; type checked by magic bytes in the first part) are
  uploaded in 8 MiB parts: `POST /service_desk/articles/<id>/videos/` opens an
  S3 multipart upload, `PUT …/videos/<v>/parts/<n>/` sends part n (strictly in
  order, a repeated part is allowed for retries), `POST …/complete/` assembles
  them. No request holds more than one part; at most 4 parts are encrypted at
  the same time per process. Limit `QDT_DOC_VIDEO_MAX_BYTES` (default 500 MiB).
- Every part is encrypted with the attachment keyring (`QDT_ATTACHMENT_KEY`,
  AES-256-GCM, 64 KiB chunks, per-object data key) before it reaches S3. The
  object format is the same as for ticket attachments. Objects live below
  `<QDT_ATTACHMENT_S3_PREFIX>/docmedia/` (production: `attachments/docmedia/`
  in bucket `rmm-tickets`), separate from the attachment janitor.
- **Playback** goes through `GET /service_desk/media/videos/<v>/stream/?t=…`
  with HTTP Range. Only the 64 KiB chunks that cover the range are fetched and
  each is authenticated before any byte is sent. `t` is an HMAC token (30 min,
  bound to the video and to staff/contact audience) issued by the media list,
  because `<video>` cannot send the Authorization header. Contact tokens only
  play videos with scan status `clean`.
- **Edit list** (`PUT …/videos/<v>/edit/`): kept segments, chapters, poster
  time. Non-destructive; the player skips cuts. No server transcoding.
  "Schnitt dauerhaft anwenden" is not offered (would need ffmpeg).
- **Animated SVGs** (`POST /service_desk/articles/<id>/svgs/`, raw body, max
  2 MiB, 10 000 elements, depth 64): parsed with a strict XML decoder, DOCTYPE,
  entities and processing instructions are refused, then rewritten from an
  allowlist (SMIL animate/animateTransform/animateMotion/set and CSS
  `@keyframes` stay; script, foreignObject, iframe/embed/object, `on*`,
  external `href`/`url()`, `@import`, `data:` other than PNG/JPEG/GIF/WebP
  images are removed). Served with `Content-Type: image/svg+xml`,
  `Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline'; img-src data:`,
  `X-Content-Type-Options: nosniff`, `Content-Disposition: inline`. The web
  client renders it in an `<iframe sandbox="allow-same-origin">` (no
  `allow-scripts`) with the same CSP.
- **Visibility**: portal and Hilfe-app readers use
  `GET /service_desk/portal/articles/<id>/media/` and `…/svgs/<s>/`, both gated by
  `portalArticleVisible` (the single article predicate). Drafts
  (`article_draft`) are never visible there.
- **Deletion**: media not embedded in the saved article body get `detached_at`;
  the janitor (inside `RunAttachmentScanner`, every 15 min) deletes them after
  24 h, aborts uploads older than 24 h and removes objects below `docmedia/`
  without a row (article deleted by cascade) after 1 h.
- **Folders**: `category` with `/` is a folder path ("Netzwerk/VPN");
  `?category=X&subfolders=true` includes subfolders, `sort=manual` uses
  `article_position`, set via `PUT /service_desk/articles/order/`.

## ClamAV

Production clamd: `StreamMaxLength 26M`, `MaxFileSize 26M`, `QDT_CLAMD_MAX_BYTES`
default 25 MiB. Decision: **limits stay unchanged**. Media up to
`QDT_CLAMD_MAX_BYTES` are scanned completely (`scan_scope=full`). Larger videos
are scanned as two streams, the first and the last `QDT_CLAMD_MAX_BYTES`
(`scan_scope=head_tail`); the container header and trailing data are covered,
the middle is not. The UI says "Teilweise geprüft (Anfang/Ende)". States are the
attachment states (`pending`, `clean`, `infected`, `unscanned`, `too_large`).
Technicians may play non-infected media in any state; contacts only `clean`.

A full scan of 500 MiB would need, for the scan path only, a separate clamd
instance with `StreamMaxLength 520M`, `MaxFileSize 520M`, `MaxScanSize 1024M`,
`StreamMaxLength` ≥ `QDT_CLAMD_MAX_BYTES` and enough RAM; the code would then
need to stream instead of buffering the window. Not implemented.

## Database (production role `cetvwjar`, tables owned by postgres)

Run `108_documentation_video.sql` as owner, then:

```sql
GRANT SELECT, INSERT, UPDATE, DELETE ON go_service_article_media TO cetvwjar;
GRANT USAGE, SELECT ON SEQUENCE go_service_article_media_id_seq TO cetvwjar;
GRANT SELECT (article_draft, article_position), INSERT (article_draft),
      UPDATE (article_draft, article_position) ON go_service_record TO cetvwjar;
```

The new binaries select and insert `article_draft`; apply 108 and the grants
before deploying them.

## nginx (api host and portal host, upstream service desk 127.0.0.1:18085)

```nginx
# Part upload: 8 MiB parts plus headroom; streamed to the backend.
location ~ ^/service_desk/articles/[0-9]+/videos/[0-9]+/parts/[0-9]+/$ {
    proxy_pass http://127.0.0.1:18085;
    client_max_body_size 9m;
    client_body_timeout 120s;
    proxy_read_timeout 120s;
    proxy_send_timeout 120s;
    proxy_request_buffering off;
    # plus the usual proxy_set_header lines
}
# SVG upload (2 MiB).
location ~ ^/service_desk/articles/[0-9]+/svgs/$ {
    proxy_pass http://127.0.0.1:18085;
    client_max_body_size 3m;
}
# Video streaming with Range: no buffering, pass Range through, long reads.
location ~ ^/service_desk/media/videos/[0-9]+/stream/$ {
    proxy_pass http://127.0.0.1:18085;
    proxy_buffering off;
    proxy_request_buffering off;
    proxy_set_header Range $http_range;
    proxy_set_header If-Range $http_if_range;
    proxy_read_timeout 120s;
    proxy_max_temp_file_size 0;
    access_log off;   # the token is in the query string
}
```

The service-desk binary accepts bodies up to 11 MiB on every route, so parts
need no binary change; the main API (`cmd/api`) allows the part route past its
4 MiB guard.

S3 bucket: add a lifecycle rule `AbortIncompleteMultipartUpload` after 2 days
for prefix `attachments/docmedia/` (covers a crash between creating an upload
and storing its row).

## Deploy order

1. Backup of the database; master key already backed up (attachments).
2. Migration 108 as owner, grants above.
3. nginx locations above, `nginx -t`, reload.
4. Binaries `service-desk` and `api` (same environment as for attachments).
5. Web build (`feat/web-docvideo`), service-desk app.
6. Check: upload a small video in an article, play, seek, cut; upload an SVG;
   publish the article and open it in the portal.

Rollback: old binaries ignore table and columns; drafts would then show in the
portal if they are `portal_visible`, so unpublish drafts first.
