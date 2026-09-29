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

test("same-origin API and WebSocket URLs work on HTTP and HTTPS", () => {
  const base = read("src/boot/axios.js").match(/export const getBaseUrl = \(\) => \{[\s\S]*?\n\};/)[0].replace("export ", "");
  const websocket = read("src/websocket/websocket.ts").match(/export function getWSUrl[\s\S]*?\n\}/)[0]
    .replace("export ", "").replace("path: string, token: string | null", "path, token");
  for (const origin of ["http://localhost:8080", "https://rmm2.example.test"]) {
    const context = { URL, process: { env: { NODE_ENV: "production" } }, window: { location: { origin } } };
    vm.createContext(context);
    vm.runInContext(read("public/env-config.js") + base + websocket + ";this.base = getBaseUrl(); this.ws = getWSUrl('dashinfo', 'a+b&c');", context);
    assert.equal(context.base, `${origin}/api`);
    const actual = new URL(context.ws);
    assert.equal(actual.protocol, origin.startsWith("https:") ? "wss:" : "ws:");
    assert.equal(actual.pathname, "/api/ws/dashinfo/");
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
