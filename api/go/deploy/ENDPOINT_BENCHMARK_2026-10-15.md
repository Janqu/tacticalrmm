# Production endpoint baseline, 2026-10-15

Measured from the developer Mac at 16:22 and 16:25 UTC. 84 requests,
concurrency 1 and 3, six samples per endpoint per concurrency. Each request
uses a fresh curl process/connection, HTTP/2, verified TLS, 8s connect and 35s
total timeout. API GETs and the read-only PATCH /alerts/ query use the configured
TRMM API key. No response bodies or credentials are retained. All responses
were 200 (GET/PATCH) or 204 (OPTIONS), with zero transport errors.

| Endpoint | Serial median / maximum ms | Concurrency 3 median / maximum ms |
|---|---:|---:|
| OPTIONS /core/customfields/ | 120 / 206 | 201 / 691 |
| GET /core/version/ | 127 / 195 | 171 / 229 |
| GET /core/customfields/ | 128 / 220 | 142 / 224 |
| GET /core/dashinfo/ | 168 / 234 | 177 / 242 |
| GET web /env-config.js | 134 / 219 | 118 / 192 |
| PATCH /alerts/, body {"top":10} | 1158 / 1296 | 1254 / 2275 |
| GET agent detail (ADM1NPL4C3) | 252 / 351 | 290 / 341 |

The repeatable outlier is the alert query. Maximum time from TLS completion
to first byte is 1156ms serial and 2165ms concurrent, versus 153ms / 199ms for
the agent detail. This interval includes network and proxy waiting as well as
application/SQL work; it is not a direct handler duration.

Source inspection: queryAlerts performs a scoped count plus ordered top-N query,
with agent/site/client joins, SNMP context handling and permission filters.
These are candidates for EXPLAIN (ANALYZE, BUFFERS) against representative data,
not evidence of a particular missing index. Do not remove permission filters.

The previous 20–30s browser stalls did not reproduce in this short series.
Six samples per cell are insufficient for useful p95/p99 tail estimates.
This is a bounded baseline, not a throughput/saturation benchmark. Requests
used API-key authentication rather than browser-token authentication and no
compression negotiation; compare like-for-like before claiming improvement.

Direct origin timing and database plans remain blocked: SSH to
console.qdt.computer failed host-key verification. No host key was accepted or
changed. Next: obtain trusted host access; correlate nginx request/upstream
timings with SQL plans, and collect browser queue/TTFB timing during a stall.

Raw timing-only evidence: /private/tmp/qdt-latency-results.json and
/private/tmp/qdt-latency-detail-results.json on the measurement machine.
No runtime configuration or production data was changed by this benchmark.

## Origin follow-up after Keeper unlock (16:26–16:29 UTC)

SSH via the existing trusted rmm.q-dt.de hostname now succeeds. Caddy already
listens on public 80/443, nginx on loopback 8080, Go on loopback 18083.
Management routes including alerts go to Go. Legacy /api/v3/ and /api/v4/
callbacks (except enrollment) still route to Django/uWSGI, which remains active.

Three authenticated top-10 alert queries per local path:

- Direct Go: 1804, 1066, 1005 ms.
- Nginx to Go: 1025, 1072, 984 ms.

This reproduces the alert latency without the public TLS/network/Caddy path.
No meaningful proxy overhead is demonstrated by these small sequential samples.

PostgreSQL has approximately 96,500 alerts; the only alert indexes are the
primary key and agent/check/task foreign-key indexes. A simple open-alert count
takes 47 ms. The source-derived superuser top-10 query with SNMP scope checks,
joins and JSON projection takes 757 ms in EXPLAIN (ANALYZE, BUFFERS).
JIT alone spends about 544 ms generating/inlining/optimizing/emitting code.
Repeating that query with SET LOCAL jit=off takes 240 ms (about 68% less).
Both transactions were read-only and rolled back; no persistent JIT change.
Data changed by one open alert between samples; these are indicative live
comparisons, not controlled throughput results or an exact captured API query.

The plan also filters about 95,200 alert rows and performs over 700,000 SNMP
join-filter rejections before top-N sorting. The next optimization should reduce
work before enrichment, preserve site permissions and validate scoped count and
top-N plans. JIT overhead is a demonstrated contributor for this SQL shape;
the sporadic 23-second preflight stalls remain separately unexplained.

## Query optimization (local code, not deployed)

- Dashboard count no longer joins display-name tables.
- Top-N selection happens before agent/site/client enrichment.
- Superusers skip the redundant all-alert-ID permission subquery; origin
  restrictions remain active for all users.
- SNMP scope excludes forbidden origin IDs with an anti-join instead of two
  correlated existence checks per alert. The origin alert_id primary key is
  non-null, making NOT IN safe here. Backup scope is unchanged.

The source-derived optimized top-10 SQL took 57.506 ms with JIT at its normal
setting, compared with the earlier 756.988 ms (~92% reduction in this SQL sample).
This is not an authenticated endpoint after-deployment measurement. No index,
service, production code or persistent database setting was changed.

Read-only old/new origin-filter comparison across 1,337 open visible unsnoozed
alerts returned zero differences for each of three scopes: all sites, even-ID
sites, and no sites. The initial all-history comparison hit its 10s timeout;
the bounded comparison used transaction-local jit=off and a 30s timeout.

HTTP API suite: 545 tests passed; git diff --check clean. Added an opt-in
PostgreSQL dashboard regression test for scoped/superuser access, a moved
fallback agent, orphan site, ordering, counts and top=0. That test could not run:
the fixed local test database at 127.0.0.1:55439 refused connections and Docker
returned an API error. Run it before deployment, then repeat authenticated
endpoint measurements (including browser-token authentication).

## Other request optimizations (local code, not deployed)

- Agent detail batches applied-policy loads: at most one policy projection query
  instead of up to four, retaining inheritance exclusions and missing-policy errors.
- Agent detail obtains alert_template_id in its existing metadata query, removing
  one additional query when a template is present.
- Dashboard selects only displayed user preferences and four core settings,
  rather than fetching/JSON-decoding entire rows including unrelated secrets.
  A read-only production size comparison measured 2,202 bytes for full core JSON
  versus 117 bytes for the four-field projection. This measures selected data,
  not endpoint latency or actual PostgreSQL wire encoding.
- Custom fields already use one SQL query and existing in-flight frontend
  deduplication; no persistent response cache was added.

Added opt-in PostgreSQL tests for batched policy mapping, duplicate policies,
inheritance blocking, exclusions, missing policies and dashboard JSON types/nulls.
Local Docker still fails with HTTP 500, including API version 1.44; these database
tests remain unexecuted. No deployment or post-change endpoint speedup measured.
