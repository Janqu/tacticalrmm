import { readFileSync } from "node:fs";
import vm from "node:vm";
import test from "node:test";
import assert from "node:assert/strict";

const source = readFileSync(new URL("../src/components/agents/BackupTab.vue", import.meta.url), "utf8");
const fn = (name) => source.match(new RegExp(`(?:async )?function ${name}\\([^]*?\\n\\}`))[0];
const deferred = () => {
  let resolve;
  const promise = new Promise((done) => { resolve = done; });
  return { promise, resolve };
};

test("backup byte counters format image sizes and invalid values", () => {
  const context = vm.createContext({});
  vm.runInContext(fn("bytes"), context);
  for (const [value, expected] of [[0,"0 B"],[512,"512 B"],[1024,"1.0 KiB"],[2**30,"1.0 GiB"],[1.5*2**40,"1.5 TiB"],[-1,"0 B"],[Infinity,"0 B"]]) {
    context.value = value;
    assert.equal(vm.runInContext("bytes(value)",context), expected);
  }
});

test("source search and type filters preserve unavailable entries and hide diagnostics from selection", () => {
  const context = {
    sources: { value: [
      { path: "zfs://tank/customer", kind: "zfs", label: "Kunden" },
      { path: "database://postgresql/customer", kind: "database", label: "Kunden", problem: "Werkzeug fehlt" },
      { path: "/home", kind: "folder" },
      { path: "", kind: "notice", problem: "Konfiguration ungültig" },
    ] },
    sourceSearch: { value: "KUNDEN" }, sourceType: { value: "database" }, computed: (fn) => fn(),
  };
  vm.createContext(context);
  const expression = source.match(/const visibleSources = computed\([^]*?\n\}\)\);/)[0];
  vm.runInContext(expression.replace("const visibleSources", "globalThis.result"), context);
  assert.equal(context.result.length, 1);
  assert.equal(context.result[0].problem, "Werkzeug fehlt");
  context.sourceType.value = "files";
  context.sourceSearch.value = "";
  vm.runInContext(expression.replace("const visibleSources", "globalThis.result"), context);
  assert.equal(context.result[0].path, "/home");
});

test("late source and browse responses cannot overwrite a newer device or dialog request", async () => {
  for (const name of ["loadSources", "browsePath"]) {
    const old = deferred();
    const current = deferred();
    let count = 0;
    const fetch = () => (++count === 1 ? old.promise : current.promise);
    const context = {
      sourceRequest: 0, selectedAgent: { value: "agent-a" }, sourcesLoading: { value: false },
      sources: { value: [] }, editor: { value: { paths: "/new" } }, selectedSources: { value: [] },
      browsePathValue: { value: "" }, browseEntries: { value: [] },
      fetchBackupSources: fetch, browseBackupSource: fetch, lines: (v) => v.split("\n"),
    };
    vm.createContext(context);
    vm.runInContext(fn("syncSourceSelection") + "\n" + fn(name), context);
    const first = vm.runInContext(`${name}("/old")`, context);
    context.selectedAgent.value = "agent-b";
    const second = vm.runInContext(`${name}("/new")`, context);
    old.resolve([{ path: "/old" }]);
    await first;
    assert.equal(context.sourcesLoading.value, true);
    assert.equal(context.sources.value.length + context.browseEntries.value.length, 0);
    current.resolve([{ path: "/new" }]);
    await second;
    assert.equal(context.sourcesLoading.value, false);
    const result = name === "loadSources" ? context.sources.value : context.browseEntries.value;
    assert.equal(result[0].path, "/new");
  }
});

test("removing an unavailable selected source preserves manual paths and other selected types", () => {
  const context = {
    sources: { value: [{ path: "database://mssql/old", problem: "Werkzeug fehlt" }, { path: "zfs://tank/data" }] },
    selectedSources: { value: ["zfs://tank/data"] },
    editor: { value: { paths: "/manual\ndatabase://mssql/old\nzfs://tank/data" } },
    lines: (value) => value.split("\n").filter(Boolean),
  };
  vm.runInNewContext(fn("syncSelectedSources") + "\nsyncSelectedSources();", context);
  assert.equal(context.editor.value.paths, "/manual\nzfs://tank/data");
  context.editor.value.paths = "/manual\ndatabase://mssql/old";
  vm.runInNewContext(fn("syncSourceSelection") + "\nsyncSourceSelection();", context);
  assert.deepEqual(Array.from(context.selectedSources.value), ["database://mssql/old"]);
});

test("save completion only closes its own device and editor session", async () => {
  for (const action of ["unchanged", "device", "dialog"]) {
    for (const editing of [false, true]) {
      const pending = deferred();
      let reloads = 0;
      let notices = 0;
      let submitted;
      const save = (payload) => { submitted = payload; return pending.promise; };
      const context = {
        editingProfile: { value: editing ? { id: 9, version: 2 } : null },
        selectedAgent: { value: "agent-a" }, editor: { value: { name: "A", paths: "/a" } },
        showEditor: { value: true }, lines: (v) => String(v || "").split("\n").filter(Boolean),
        buildSchedule: () => "", saveBackupProfile: save, editBackupProfile: (_, payload) => save(payload),
        notifySuccess: () => { notices++; }, load: async () => { reloads++; },
        // saveProfile refuses an incomplete schedule before it reaches the API.
        scheduleProblem: () => "", editorError: { value: "" },
      };
      vm.createContext(context);
      vm.runInContext(fn("saveProfile"), context);
      const first = vm.runInContext("saveProfile()", context);
      if (action === "device") context.selectedAgent.value = "agent-b";
      if (action === "dialog") context.editor.value = { name: "new unsaved draft", paths: "/b" };
      pending.resolve();
      await first;
      assert.equal(submitted.agent, "agent-a");
      assert.equal(context.showEditor.value, action !== "unchanged");
      assert.equal(reloads, action === "unchanged" ? 1 : 0);
      assert.equal(notices, action === "unchanged" ? 1 : 0);
    }
  }
});

test("an incomplete schedule is refused before the profile is sent", async () => {
  let submitted = false;
  const context = {
    editingProfile: { value: null },
    selectedAgent: { value: "agent-a" },
    editor: { value: { name: "A", paths: "/a", schedule_kind: "weekly", schedule_weekdays: [] } },
    showEditor: { value: true },
    lines: (v) => String(v || "").split("\n").filter(Boolean),
    buildSchedule: () => "",
    saveBackupProfile: async () => { submitted = true; },
    editBackupProfile: async () => { submitted = true; },
    notifySuccess: () => {},
    load: async () => {},
    scheduleProblem: (value) => (value.schedule_kind === "weekly" && !value.schedule_weekdays.length ? "Mindestens einen Wochentag auswählen." : ""),
    editorError: { value: "" },
  };
  vm.createContext(context);
  vm.runInContext(fn("saveProfile"), context);
  await vm.runInContext("saveProfile()", context);
  assert.equal(submitted, false);
  assert.match(context.editorError.value, /Wochentag/);
  assert.equal(context.showEditor.value, true);
});
