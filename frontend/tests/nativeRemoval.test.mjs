import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

const read = (path) => readFileSync(new URL(path, import.meta.url), "utf8");
const api = read("../src/api/agents.js");
const menu = read("../src/components/agents/AgentActionMenu.vue");
const confirm = read("../src/components/agents/ConfirmYesDialog.vue");

test("online removal keeps the existing API and confirms native uninstall", () => {
  assert.match(api, /removeAgent\(agent_id, force = false\)/);
  assert.match(menu, /Go-Agent deinstallieren/);
  assert.match(menu, /: "uninstallation of the native Go-Agent"/);
  assert.match(menu, /: "Deinstallieren"/);
  assert.match(menu, /else if \(data\.status === "online"\) \{[\s\n]*deleteAgent\(agent\)/);
});

test("offline removal is explicit, destructive, and requires a second exact confirmation", () => {
  const offline = menu.match(/if \(data\.status === "offline"\) \{[\s\S]*?\n        \} else if/)[0];
  assert.match(offline, /nur der RMM-Datensatz gelöscht/);
  assert.match(offline, /bleibt auf dem Gerät installiert/);
  assert.match(offline, /nicht mehr verwaltet/);
  assert.match(offline, /manuell deinstalliert/);
  assert.match(offline, /cancel: \{ label: "Abbrechen", flat: true \}/);
  assert.match(offline, /ok: \{ label: "Nur RMM-Datensatz entfernen", color: "negative" \}/);
  assert.match(offline, /persistent: true/);
  assert.match(offline, /\.onOk\(\(\) => deleteAgent\(agent, true\)\)/);

  assert.match(menu, /actionVerb: force[\s\S]*forced removal of the RMM record only/);
  assert.match(menu, /title: force[\s\S]*Nur RMM-Datensatz entfernen/);
  assert.match(confirm, /toLowerCase\(\) === 'yes'/);
  assert.match(confirm, /:disable="\(model \|\| ''\)\.toLowerCase\(\) !== 'yes'"/);
});

test("force query is sent only for the explicit offline branch", () => {
  assert.match(
    api,
    /axios\.delete\(`\$\{baseUrl\}\/\$\{agent_id\}\/`, \{[\s\S]*params: force \? \{ force: true \} : undefined/,
  );
  assert.match(menu, /removeAgent\(agent\.agent_id, force\)/);
  assert.match(menu, /function deleteAgent\(agent, force = false\)/);
});

test("unused Mesh removal launch helpers are absent", () => {
  assert.doesNotMatch(api, /fetchAgentMeshCentralURLs|fetchAgentWebVNCUrl/);
  assert.doesNotMatch(menu, /MeshCentral|Mesh-Agent|Mesh Agent/);
});
