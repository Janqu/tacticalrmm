import { readFileSync } from "node:fs";
import test from "node:test";
import assert from "node:assert/strict";

const source = readFileSync(new URL("../src/components/modals/agents/UpdateAgents.vue", import.meta.url), "utf8");
const update = new Function(`return {${source.match(/async update\(\) \{[\s\S]*?\n    },/)[0]}}`)().update;

test("update handles failure, blocks repeat clicks and reports actual queue counts", async () => {
  let calls = 0, closed = 0, message;
  let reject;
  const vm = {
    group: ["agent"], version: "2.11.1-qdt6", updating: false,
    $emit() { closed++; }, notifySuccess(text) { message = text; },
    $axios: { post(path, data) {
      calls++;
      assert.equal(path, "/agents/update/");
      assert.deepEqual(data, { agent_ids: ["agent"], version: "2.11.1-qdt6" });
      return new Promise((_, fail) => { reject = fail; });
    } },
  };
  const first = update.call(vm);
  assert.equal(vm.updating, true);
  await update.call(vm);
  assert.equal(calls, 1);
  reject({ response: { data: { detail: "Delivery uncertain" } } });
  await first;
  assert.equal(vm.updating, false);
  assert.equal(vm.updateError, "Delivery uncertain");
  assert.equal(closed, 0);
  vm.$axios.post = async () => ({ data: { queued: 0, skipped: 1 } });
  await update.call(vm);
  assert.equal(closed, 1);
  assert.match(message, /^0 Updates beauftragt; 1 /);
  assert.equal(vm.updateError, "");
  assert.equal(vm.updating, false);
});
