# API/frontend trial error observations

Observed 2026-09-27, after corrected Go activation at 13:30:42 UTC.

- Go service journal: no entries since the corrected activation at the time read.
- API nginx error log: repeated `/natsws` upstream connection resets (errno 104)
  to `127.0.0.1:9235`, including before and after the corrected activation.
  This path remains on the existing NATS proxy, not the new Go upstream.
- Frontend JavaScript console: no application error visible in the opened Chrome
  RMM session. Preserve log was enabled for navigation/reloads. The sole visible
  message was from an installed browser extension.
- The prior false license warning was fixed and verified: both Django and Go
  report `token_is_expired=false`.

Existing server log locations:

- `journalctl -u rmm-go-trial`
- `/rmm/api/tacticalrmm/tacticalrmm/private/log/error.log`
- `/var/log/nginx/frontend-error.log`

Additional JSON error-access logs were prepared but have NOT been installed:
Keeper began rejecting production SSH authentication again. The planned logs
exclude query strings, bodies, IP addresses and authentication headers, and
redact session/token paths. Browser JavaScript errors are separate from these
HTTP access logs; no centralized browser-error collector was installed.
