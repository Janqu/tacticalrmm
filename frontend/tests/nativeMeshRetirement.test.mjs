import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

const read = (path) => readFileSync(new URL(path, import.meta.url), "utf8");
const roles = read("../src/components/accounts/RolesForm.vue");
const settings = read(
  "../src/components/modals/coresettings/EditCoreSettings.vue",
);
const summary = read("../src/components/agents/SummaryTab.vue");
const checks = read("../src/composables/checks.js");
const editAgent = read("../src/components/modals/agents/EditAgent.vue");

test("legacy permission field is presented as native remote control", () => {
  assert.match(roles, /v-model="localRole\.can_use_mesh"/);
  assert.match(roles, /label="Use Native Remote Control"/);
  assert.doesNotMatch(roles, /Use MeshCentral|Use Mesh Agent/i);
});

test("active settings and agent status no longer advertise Mesh", () => {
  assert.doesNotMatch(settings, /meshcentral|MeshCentral|mesh_/i);
  assert.doesNotMatch(summary, /meshHint|Mesh: (?:veraltet|fehlt|Service|OK)/);
  assert.doesNotMatch(checks, /Mesh Agent background service/);
});

test("compatibility agent fields remain available for existing records", () => {
  assert.match(editAgent, /"mesh_node_id"/);
});
