import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

const read = (path) =>
  readFileSync(new URL(`../${path}`, import.meta.url), "utf8");

const agents = read("src/api/agents.js");
const routes = read("src/router/routes.js");
const vnc = read("src/views/WebVNC.vue");
const rdp = read("src/views/WebRDP.vue");
const packageJSON = JSON.parse(read("package.json"));
const lock = read("package-lock.json");

test("remote proxy session helpers keep credentials out of websocket URLs", () => {
  assert.match(agents, /createAgentRemoteProxySession/);
  assert.match(agents, /remote-proxy\/session\//);
  assert.match(agents, /axios\.post\([\s\S]*?payload/);
  assert.match(
    agents,
    /agent\/\$\{encodeURIComponent\(agent_id\)\}\/remote-proxy\/\$\{encodeURIComponent\(session_id\)\}/,
  );
  assert.match(agents, /getWSUrl\([\s\S]*?,[\s\n]*null,[\s\n]*\)/);
  assert.doesNotMatch(agents, /remote-proxy[^\n]*(password|username|domain|access_token)/i);
});

test("remote proxy helpers reject unsupported protocols and unsafe ports", () => {
  assert.match(agents, /protocol !== "vnc" && protocol !== "rdp"/);
  assert.match(agents, /port !== 3389/);
  assert.match(agents, /port !== 5900/);
  assert.match(agents, /REMOTE_PROXY_ENABLED === true/);
});

test("VNC and RDP pages are capability and feature gated without Mesh", () => {
  for (const [view, capability] of [
    [vnc, "vnc_tunnel"],
    [rdp, "rdp_tunnel"],
  ]) {
    assert.match(view, /remoteProxyEnabled\(\)/);
    assert.match(view, new RegExp(capability));
    assert.match(view, /fetchAgent\(params\.agent_id\)/);
    assert.doesNotMatch(view, /meshcentral|mesh\.q-dt|fetchAgentWebVNCUrl|iframe/i);
  }
  assert.match(routes, /path: "\/webrdp\/:agent_id"[\s\S]*?requireAuth: true/);
});

test("RDP uses the pinned Apache 1.6 client and keeps credentials in the POST body", () => {
  assert.equal(
    packageJSON.dependencies["@pelotech/guacamole-common-js"],
    "1.6.0",
  );
  assert.match(lock, /"@pelotech\/guacamole-common-js": "1\.6\.0"/);
  assert.match(lock, /Fje2HEYH9GWiXoCwN\+CyjXeWvqbeMvqffrLxApyEG45GQ5xclWY\+CI\+12TxnAG0RohBrCshAxNpEHoHJaFD1yA==/);
  assert.match(rdp, /v-model="credentials\.username"/);
  assert.match(rdp, /v-model="credentials\.password"/);
  assert.match(rdp, /v-model="credentials\.domain"/);
  assert.match(rdp, /createAgentRemoteProxySession\(params\.agent_id,[\s\S]*?username: credentials\.username,[\s\S]*?password: credentials\.password,[\s\S]*?domain: credentials\.domain/);
  assert.doesNotMatch(rdp, /localStorage|sessionStorage|URLSearchParams|console\./);
});

test("RDP connects through Guacamole websocket with restricted features", () => {
  assert.match(rdp, /new Guacamole\.WebSocketTunnel\(/);
  assert.match(rdp, /new Guacamole\.Client\(tunnel\)/);
  assert.match(rdp, /getAgentRemoteProxyURL\(params\.agent_id, session_id\)/);
  assert.match(rdp, /client\.connect\(""\)/);
  assert.match(rdp, /clipboard: false/);
  assert.match(rdp, /file_transfer: false/);
  assert.match(rdp, /drive: false/);
  assert.match(rdp, /audio: false/);
  assert.match(rdp, /client\.onclipboard = null/);
  assert.match(rdp, /client\.onfile = null/);
  assert.match(rdp, /client\.onfilesystem = null/);
});

test("RDP input is focus-bound, resized, and always disconnected", () => {
  assert.match(rdp, /new Guacamole\.Keyboard\(stage\.value\)/);
  assert.match(rdp, /if \(!focused\.value\) return false/);
  assert.match(rdp, /client\.sendKeyEvent\(1, keysym\)/);
  assert.match(rdp, /client\.sendKeyEvent\(0, keysym\)/);
  assert.match(rdp, /new ResizeObserver\(resizeRemote\)/);
  assert.match(rdp, /client\.sendSize\(width, height\)/);
  assert.match(rdp, /onBeforeUnmount\(disconnect\)/);
  assert.match(rdp, /client\?\.disconnect\(\)/);
  assert.match(rdp, /keyboard\?\.reset\(\)/);
});
