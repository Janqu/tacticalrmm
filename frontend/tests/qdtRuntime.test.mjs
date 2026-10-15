import { readFileSync } from "node:fs";
import vm from "node:vm";
import test from "node:test";
import assert from "node:assert/strict";

const read = path => readFileSync(new URL(`../${path}`, import.meta.url), "utf8");

test("QDT branding preserves the upstream license", () => {
  const pkg = JSON.parse(read("package.json"));
  assert.equal(pkg.name, "qdt-rmm-web");
  assert.equal(pkg.productName, "QDT RMM");
  assert.match(read("src/views/LoginView.vue"), /QDT RMM Console/);
  assert.match(read("src/layouts/MainLayout.vue"), /QDT RMM/);
  assert.match(read("LICENSE.md"), /Copyright © 2022 AmidaWare LLC/);
});

test("production API uses configured API host while WebSocket stays same-origin", () => {
  const base = read("src/boot/axios.js").match(/export const getBaseUrl = \(\) => \{[\s\S]*?\n\};/)[0].replace("export ", "");
  const websocket = read("src/websocket/websocket.ts").match(/export function getWSUrl[\s\S]*?\n\}/)[0]
    .replace("export ", "").replace("path: string, token: string | null", "path, token");
  for (const origin of ["http://localhost:8080", "https://rmm2.example.test"]) {
    const context = { URL, process: { env: { NODE_ENV: "production" } }, window: { location: { origin } } };
    vm.createContext(context);
    vm.runInContext(read("public/env-config.js") + base + websocket + ";this.base = getBaseUrl(); this.ws = getWSUrl('dashinfo', 'a+b&c');", context);
    assert.equal(context.base, "https://api.q-dt.de");
    const actual = new URL(context.ws);
    assert.equal(actual.protocol, "wss:");
    assert.equal(actual.host, "api.q-dt.de");
    assert.equal(actual.pathname, "/ws/dashinfo/");
    assert.equal(actual.searchParams.get("access_token"), "a+b&c");
  }
});

test("absolute runtime API URLs remain supported", () => {
  const source = read("src/boot/axios.js").match(/export const getBaseUrl = \(\) => \{[\s\S]*?\n\};/)[0].replace("export ", "");
  const context = { URL, process: { env: { NODE_ENV: "production" } }, window: { location: { origin: "https://rmm.example.test" }, _env_: { PROD_URL: "https://api.example.test/" } } };
  vm.createContext(context);
  vm.runInContext(source + ";this.url = getBaseUrl();", context);
  assert.equal(context.url, "https://api.example.test");
});

test("Matrix channel management remains reachable from settings", () => {
  const fileBar = read("src/components/FileBar.vue");
  assert.match(fileBar, /Matrix-Kanäle/);
  assert.match(fileBar, /showMatrixChannels/);
  assert.match(fileBar, /components\/qdt\/MatrixChannels\.vue/);
});

test("Windows agent installation exposes the token-first workflow", () => {
  assert.match(read("src/components/modals/agents/InstallAgent.vue"), /Installations-Token erstellen/);
  const download = read("src/components/modals/agents/AgentDownload.vue");
  assert.match(download, /Installations-Token/);
  assert.match(download, /Token kopieren/);
  assert.match(download, /Signierten Agent herunterladen/);
});
