import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import vm from "node:vm";

const read = (path) => readFileSync(new URL(path, import.meta.url), "utf8");
const api = read("../src/api/agents.js");
const modal = read("../src/components/modals/agents/AgentRecovery.vue");
const menu = read("../src/components/agents/AgentActionMenu.vue");
const fileBar = read("../src/components/FileBar.vue");

test("single-agent recovery is Go-agent only and explains offline reinstall", () => {
  assert.match(api, /post\(`\$\{baseUrl\}\/\$\{agent_id\}\/recover\/`, payload/);
  assert.match(api, /status === 409/);
  assert.match(modal, /\{ mode: "tacagent" \}/);
  assert.match(modal, /result\?\.status === "offline_requires_reinstall"/);
  assert.match(modal, /offline und muss manuell neu installiert werden/);
  assert.match(menu, /Go-Agent neu starten/);
  assert.doesNotMatch(modal, /mode: "mesh"|val="mesh"|Mesh Agent/i);
  assert.doesNotMatch(api, /sendAgentRecoverMesh|meshcentral\/recover/);
});

test("bulk recovery keeps its compatible route and native wording", () => {
  assert.match(fileBar, /\.get\("\/agents\/bulkrecovery\/"\)/);
  assert.match(fileBar, /Alle Go-Agents neu starten/);
  assert.match(fileBar, /Offline oder fehlende Agents müssen manuell neu installiert werden/);
  assert.doesNotMatch(fileBar, /reinstall\/repair the Tactical and Mesh Agents/);
});

test("wake-on-LAN keeps the compatible native API route", () => {
  assert.match(api, /post\(`\$\{baseUrl\}\/\$\{agent_id\}\/wol\/`, null,/);
  assert.match(menu, /Wake-Up \(WoL\)/);
  assert.doesNotMatch(menu, /MeshCentral Wake|Mesh Wake/i);
});

test("wake-on-LAN failures are concise and do not expose network identifiers", () => {
  assert.match(api, /status === 400 \|\| status === 502/);
  const declaration = menu
    .match(/    function wolFailureMessage\(error\) \{[\s\S]*?\n    \}/)[0]
    .replace(/^    /gm, "");
  const context = vm.createContext({});
  vm.runInContext(declaration, context);
  const message = (detail) =>
    vm.runInContext("wolFailureMessage(error)", Object.assign(context, {
      error: { response: { data: detail } },
    }));
  assert.match(message("Wake-on-LAN requires a MAC address in agent inventory."), /Netzwerkinventar fehlt oder ist veraltet/);
  assert.match(message("Wake-on-LAN requires an IPv4 subnet in agent inventory."), /Netzwerkinventar fehlt oder ist veraltet/);
  assert.match(message("Wake-on-LAN requires an online relay agent in the same site."), /Kein geeigneter Online-Agent/);
  assert.match(message("Wake-on-LAN was not confirmed by a relay agent."), /kontaktiert.*nicht bestätigt/);
  for (const text of [
    message("Wake-on-LAN requires a MAC address in agent inventory."),
    message("Wake-on-LAN was not confirmed by a relay agent."),
  ]) {
    assert.doesNotMatch(text, /(?:\d{1,3}\.){3}\d{1,3}|(?:[0-9a-f]{2}:){5}[0-9a-f]{2}/i);
  }
});
