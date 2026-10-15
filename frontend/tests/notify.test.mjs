import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import vm from "node:vm";

// The toast store replaces Quasar's Notify plugin; the mapping of Quasar's
// option names is the part every converted call site depends on.
function loadStore() {
  const source = readFileSync(
    new URL("../src/composables/useNotify.ts", import.meta.url),
    "utf8",
  );
  // Strip the types, so the plain store code can run in a VM.
  const js = source
    .replace(/import[^\n]*\n/g, "")
    .replace(/export type NotifyVariant[\s\S]*?;\n/, "")
    .replace(/(export )?interface \w+ \{[\s\S]*?\n\}\n/g, "")
    .replace(/: Record<string, NotifyVariant>/g, "")
    .replace(/<NotifyItem\[\]>/g, "")
    .replace(
      /message: string, options: NotifyOptions = \{\}/g,
      "message, options = {}",
    )
    .replace(/\(id: number\)/g, "(id)")
    .replace(/export function/g, "function");
  const context = {
    ref: (value) => ({ value }),
    timers: [],
    setTimeout: (fn) => context.timers.push(fn),
  };
  vm.createContext(context);
  vm.runInContext(js + "\nthis.useNotify = useNotify;", context);
  return { ...context.useNotify(), timers: context.timers };
}

test("quasar type names map onto the toast variants", () => {
  const { notify, items } = loadStore();
  notify("a", { type: "positive" });
  notify("b", { type: "negative" });
  notify("c", { color: "warning" });
  notify("d", { type: "nonsense" });
  // Array.from, so the comparison is against an array of this realm.
  assert.deepEqual(Array.from(items.value, (item) => item.variant), [
    "success",
    "destructive",
    "warning",
    "default",
  ]);
});

test("a caption survives and an explicit variant wins over the type", () => {
  const { notify, items } = loadStore();
  notify("msg", { type: "positive", variant: "info", caption: "detail" });
  assert.equal(items.value[0].variant, "info");
  assert.equal(items.value[0].caption, "detail");
});

test("a zero timeout stays until it is dismissed by hand", () => {
  const { notify, dismiss, items, timers } = loadStore();
  const sticky = notify("stays", { timeout: 0 });
  notify("goes", { timeout: 2000 });
  assert.equal(timers.length, 1, "only the timed toast schedules a dismissal");
  dismiss(sticky);
  assert.deepEqual(Array.from(items.value, (item) => item.message), ["goes"]);
});
