# QDT RMM frontend

Self-contained source snapshot of `tacticalrmm-web` commit
`60f5b8d0b1e217d234dee4676e12ae277660180c`, with QDT RMM branding and
same-origin Docker API configuration. The upstream license is preserved in
`LICENSE.md` and included in the image.

Build with Node 24: `npm ci && npm run build`.
Check the runtime integration with `node --test tests/qdtRuntime.test.mjs`
and the emitted styles with `node scripts/check-build.mjs`.

The image serves port 80. The stack mounts its nginx configuration to route
`/api/` (including WebSockets) to Go, removing that prefix. Runtime
`public/env-config.js` uses the browser origin, so HTTP local tests and HTTPS
deployments work without rebuilding or embedding deployment secrets.

This is the latest Pinia/UI source, not the older deployed Vuex bundle. Some
older SNMP bulk-scan enhancements are absent in this source. The imported
legacy test suite exposes four existing source/test mismatches in
`overviewUi.test.mjs` and `snmpScan.test.mjs`; these are not suppressed by the
Docker runtime checks.
