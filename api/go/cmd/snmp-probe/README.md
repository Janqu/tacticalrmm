# Native SNMP polling and diagnostics

This Go command implements scheduled polling and the dump/scan diagnostics of
the existing Python probe. It runs on a machine that can reach the site's SNMP
devices. Scheduled polling uses the existing site-scoped API contract. The
command does not schedule itself or replace tasks.

Build from `api/go`:

```sh
CGO_ENABLED=0 go build -trimpath -o qdt-snmp-probe ./cmd/snmp-probe
./qdt-snmp-probe --url https://api.example.com --agent-id AGENT_ID \
  --api-key-file /secure/site-probe.key
```

Use the dedicated `snmp-probe-<site>` API key already provisioned for this probe,
not an administrator key. Keep its file owner-only (0600 on Unix, restricted ACL
on Windows). `QDT_SNMP_API_KEY` is an alternative to the file. Scheduled polling
does not print API keys or communities, or pass them as command-line arguments.
HTTPS verification is mandatory; redirects are rejected. Private CA certificates
must be trusted by the operating system. There is no `--insecure` option.

## Implemented

- SNMPv2c via pinned GoSNMP; no Python, net-snmp executable or CGO dependency.
- Printer page counters, serial/model, supplies and paper trays; negative
  capacity/level sentinels remain unknown rather than becoming empty readings.
  Supply and tray tables are walked (any hrDeviceIndex, sparse indexes, up to
  24 supplies and 8 trays); a failed walk falls back to indexes 1–8 on device 1.
  A supply name without a colour gets the colorant (`supply.toner_cyan`);
  duplicate names keep the first plain and add the index to later ones.
- USV charge, remaining minutes, battery status and output load; generic uptime
  and interface counts; custom OID maps with scale and percentage conversion.
- Brother toner records and Zebra status/error bits. Explicit Brother metric
  mappings retain precedence over vendor defaults.
- Switch IF-MIB and PoE snapshots, sparse ifIndex values, bounded walks and
  incomplete markers. Counter64 values remain decimal strings in JSON.
- At most eight concurrent devices, batches of 25 completed readings, bounded
  API responses, at most 1000 devices and 64 metrics per device. Failed or
  ambiguous HTTP delivery is not retried automatically. The API must acknowledge
  the expected device count before a batch is reported as posted.
- `--timeout` in seconds (default 2, range 0.1–10), `--retries` (default 1, range
  0–2); 120-second device deadline, 40-second switch snapshot deadline and
  15-minute overall deadline. Nonzero exit on unreachable devices, invalid
  configuration, deadline/cancellation or delivery failure.

## Device diagnostics

These modes require no API connection, agent ID or site key. Use
`QDT_SNMP_COMMUNITY` for a private community; otherwise the default is `public`. `--community` is also
accepted for compatibility, but exposes the value in the process arguments.

```sh
./qdt-snmp-probe --dump 192.0.2.10 --port 161
./qdt-snmp-probe --scan 192.0.2.0/24
```

`--dump` walks the eight existing diagnostic MIB subtrees, decodes supplies and
paper trays, and returns `suggested_metric_map` plus raw OIDs. Unknown/sentinel
levels produce no suggested percentage. Each walk is limited to 200 rows and the
dump has a 120-second deadline. A partial result carries `incomplete: true` and
exit code 1; its raw subtrees identify incomplete walks. Unicode is emitted as
UTF-8 JSON. The existing JSON fields used by the device form are retained.

`--scan` accepts IPv4 CIDRs up to /22, with at most 64 concurrent requests and a
90-second overall deadline. It uses the same timeout/retry flags as polling.
Network/broadcast addresses are excluded except on /31 and /32. Results are a
numerically sorted JSON array with the existing identity/type/vendor hints.
Cancellation or deadline expiry returns exit code 1 instead of an apparently
complete scan. Neither mode writes devices, metrics or alerts to the API.
Dump and scan cannot be combined with each other or with API options.

## Provisioning cutover

The API provisions platform launchers (`payloads/snmp_probe_windows.cmd` /
`payloads/snmp_probe_unix.sh`) that exec this binary from the agent ProgramDir
(`C:\Program Files\TacticalAgent\qdt-snmp-probe.exe` or
`/opt/tacticalagent/qdt-snmp-probe`). Scheduled tasks pass `--url` and
`--agent-id` plus `QDT_SNMP_API_KEY` via env (not argv).

Before repairing a site:

1. Build and place the matching binary next to the agent
   (`go run ./api/go/cmd/build-agents` also emits `qdt-snmp-probe-*`).
2. Repair the site poller in the UI so the launcher script and task replace the
   old Python payload.
3. Confirm readings/alerts; keep a rollback copy of the previous task and avoid
   two simultaneous producers.

Discovery already uses the native agent `snmp_dump` path when this binary is
installed. Identity-scan integration remains the separate agent patch under
`docker/qdt-rmm/agent-snmp-patch/`.

## Checks

```sh
go test -race ./cmd/snmp-probe
```

Tests cover metrics, sentinels, mappings, vendor decoding, large counters,
incomplete snapshots, input limits, batching, failed delivery, diagnostic mapping,
scan bounds/cancellation and both diagnostic CLI modes. HTTP and UDP
tests use loopback-only synthetic servers. No customer devices or live API keys
are used; successful tests are not a substitute for the site cutover check.
