import { readFileSync } from "node:fs";
import vm from "node:vm";
import test from "node:test";
import assert from "node:assert/strict";

test("deselecting a Proxmox guest removes it from the saved selection and preserves manual paths", () => {
  const source = readFileSync(new URL("../src/components/agents/BackupTab.vue", import.meta.url), "utf8");
  const fn = source.match(/function syncSelectedSources\(\) \{[\s\S]*?\n\}/)[0];
  const context = {
    sources: { value: [{ path: "proxmox://qemu/100" }, { path: "proxmox://lxc/101" }] },
    selectedSources: { value: ["proxmox://lxc/101"] },
    editor: { value: { paths: "/etc\nproxmox://qemu/100\nproxmox://lxc/101" } },
    lines: value => value.split("\n").filter(Boolean),
  };
  vm.runInNewContext(fn + "\nsyncSelectedSources();", context);
  assert.equal(context.editor.value.paths, "/etc\nproxmox://lxc/101");
});
