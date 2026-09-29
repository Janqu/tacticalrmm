import { readFileSync } from "node:fs";
import vm from "node:vm";
import test from "node:test";
import assert from "node:assert/strict";

test("overview table keeps site names searchable and numeric columns sortable", () => {
  const source = readFileSync(new URL("../src/components/qdt/CustomerOverview.vue", import.meta.url), "utf8")
    .split("<script setup>")[1].split("</script>")[0].replace(/^import .*?;\n/gms, "");
  const context = {
    ref: value => ({ value }), computed: fn => ({ get value() { return fn(); } }),
    defineProps: () => ({ scope: {} }), defineEmits() {}, watch() {}, onBeforeUnmount() {},
  };
  vm.createContext(context);
  vm.runInContext(source + "\nthis.state = { agents, devices, groups, groupColumns };", context);
  const { agents, devices, groups, groupColumns } = context.state;
  agents.value = [{ client_name: "Kunde", site_name: "Empfang", status: "offline" }];
  devices.value = [{ client_name: "Kunde", site_name: "Empfang" }];
  assert.equal(groups.value.length, 1);
  assert.equal(groupColumns[0].field(groups.value[0]), "Kunde Empfang");
  assert.equal(groups.value[0].offline, 1);
  assert.equal(groups.value[0].snmp, 1);
  assert.ok(groupColumns.every(column => column.sortable));
});
