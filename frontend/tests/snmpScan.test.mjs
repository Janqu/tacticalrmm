import { readFileSync } from "node:fs";
import vm from "node:vm";
import test from "node:test";
import assert from "node:assert/strict";

const source = readFileSync(new URL("../src/components/qdt/SnmpScanDialog.vue", import.meta.url), "utf8")
  .split("<script setup>")[1].split("</script>")[0].replace(/^import .*?;\n/gms, "");
function setup() {
  const existing = [];
  const calls = [];
  let fail = true;
  const context = {
    ref: value => ({ value }), computed: fn => ({ get value() { return fn(); } }),
    defineProps: () => ({ site: 7 }), defineEmits() {}, onMounted() {}, watch() {}, onBeforeUnmount() {},
    useDialogComponent: () => ({ onDialogHide() {}, onDialogOK() {}, onDialogCancel() {} }),
    useSiteDropdown: () => ({ siteOptions: { value: [] } }),
    notifyError: message => { throw Error(message); },
    scanSnmpSubnet: async () => [1, 2, 3].map(n => ({ ip: `192.0.2.${n}`, sys_name: `Device ${n}` })),
    fetchSnmpDevices: async () => [...existing],
    fetchSnmpDevicePresets: async () => [],
    addSnmpDevice: async payload => {
      calls.push(payload);
      if (payload.ip.endsWith(".3") && fail) { fail = false; throw Error("temporary"); }
      existing.push(payload);
      return payload;
    },
  };
  vm.createContext(context);
  vm.runInContext(source + "\nthis.state = {form, results, scan, selectAll, saveSelected, selected, saving};", context);
  context.state.form.value = { site: 7, cidr: "192.0.2.0/24", port: 1161, community: "custom-community" };
  return { ...context.state, existing, calls };
}
test("bulk selection preserves connection settings, skips existing devices and retries only failures", async () => {
  const s = setup();
  s.existing.push({ ip: "192.0.2.1", port: 1161 });
  await s.scan();
  s.selectAll(true);
  assert.equal(s.selected.value.length, 2);
  s.results.value[1].device_type = "printer";
  await s.saveSelected();
  assert.equal(s.calls.length, 2);
  assert.equal(s.calls[0].community, "custom-community");
  assert.equal(s.calls[0].port, 1161);
  assert.equal(s.calls[0].site, 7);
  assert.equal(s.calls[0].device_type, "printer");
  assert.equal(s.selected.value.length, 1);
  await s.saveSelected();
  assert.equal(s.calls.length, 3);
  assert.equal(s.calls[2].ip, "192.0.2.3");
  assert.equal(s.selected.value.length, 0);
  assert.equal(s.saving.value, false);
});
test("refresh before saving skips a device created since the scan", async () => {
  const s = setup();
  await s.scan();
  s.results.value[0].selected = true;
  s.existing.push({ ip: "192.0.2.1", port: 1161 });
  await s.saveSelected();
  assert.equal(s.calls.length, 0);
  assert.equal(s.results.value[0].status, "Bereits vorhanden");
});

test("rescan preserves the saved type of an existing device", async () => {
 const s=setup();
 s.existing.push({ip:"192.0.2.1",port:1161,device_type:"printer"});
 await s.scan();
 assert.equal(s.results.value[0].device_type,"printer");
 assert.equal(s.results.value[1].device_type,"other");
});
