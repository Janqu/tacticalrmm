import { readFileSync } from "node:fs";
import test from "node:test";
import assert from "node:assert/strict";
import vm from "node:vm";
import * as Vue from "vue";
import { renderToString } from "@vue/server-renderer";
import { parse, compileScript } from "@vue/compiler-sfc";

const source = readFileSync(new URL("../src/components/agents/ProxmoxOverview.vue", import.meta.url), "utf8");
const { descriptor } = parse(source);
const compiled = compileScript(descriptor, { id: "proxmox-test", inlineTemplate: true }).content
  .replace(/import \{([^}]+)\} from ["']vue["'];?/g, (_, names) => `const {${names.replace(/\bas\b/g, ":")}} = Vue;`)
  .replace(/^import .*;\n/gm, "")
  .replace("export default", "return");
const formatSource = readFileSync(new URL("../src/utils/format.ts", import.meta.url), "utf8");
const bytes = new Function(formatSource.match(/export function bytes2Human[\s\S]*?\n\}/)[0]
  .replace("export ", "").replace("bytes: number", "bytes") + ";return bytes2Human;")();
const Badge = { setup: (_, { slots }) => () => Vue.h("span", {}, slots.default?.()) };
const Overview = new Function("Vue", "Badge", "Layers", "bytes", compiled)(Vue, Badge, { render: () => null }, bytes);
const info = {
  node: "pve1", version: "9.0.3", collected_at: "2026-10-02T08:00:00Z", vms: 1, containers: 1, errors: [],
  guests: [
    { type: "qemu", vmid: 100, name: "<script>unsafe</script>", status: "running", cpu: 0.25, cpus: 4, mem: 1073741824, maxmem: 4294967296, maxdisk: 68719476736 },
    { type: "lxc", vmid: 101, name: "dns", status: "stopped", cpu: 0, cpus: 2, mem: 0, maxmem: 536870912, maxdisk: 8589934592, template: 1 },
  ],
};

test("overview renders both guest kinds, resources, status and escaped names", async () => {
  const html = await renderToString(Vue.createSSRApp(Overview, { info, hostStatus: "online" }));
  for (const text of ["Proxmox VE 9.0.3", "VM 100", "LXC 101", "Läuft", "Gestoppt", "25.0 %", "1 GB", "4 GB", "Vorlage", "Erfasst:"]) assert.ok(html.includes(text), text);
  assert.ok(html.includes("&lt;script&gt;unsafe&lt;/script&gt;"));
  assert.ok(!html.includes("<script>"));
  assert.ok(!html.includes("Host offline"));
});

test("offline and failed collection are not displayed as an empty healthy host", async () => {
  const html = await renderToString(Vue.createSSRApp(Overview, { info: { ...info, guests: [], errors: ["lxc: permission denied"] }, hostStatus: "offline" }));
  assert.ok(html.includes("Host offline"));
  assert.ok(html.includes("Inventarisierung unvollständig"));
  assert.ok(html.includes("Gästeliste nicht verfügbar"));
  assert.ok(!html.includes("Keine lokalen VMs"));
});

test("device search finds Proxmox hosts and guests while respecting offline filters", () => {
  const table = readFileSync(new URL("../src/components/AgentTable.vue", import.meta.url), "utf8");
  const method = table.slice(table.indexOf("    filterTable("), table.indexOf("    rowDoubleClicked("));
  const context = {};
  vm.runInNewContext("this.filter = ({" + method + "}).filterTable;", context);
  const host = { hostname: "node", status: "online", proxmox: info };
  const ordinary = { hostname: "desktop", status: "online" };
  const cell = (column, row) => row[column.field];
  for (const term of ["proxmox", "dns", "100"]) {
    assert.deepEqual(context.filter([host, ordinary], term, [{ field: "hostname" }], cell), [host]);
  }
  assert.equal(context.filter([host], "is:offline dns", [], cell).length, 0);
  assert.ok(table.includes('row-key="agent_id"'));
});
