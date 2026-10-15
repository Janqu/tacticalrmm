import { readFileSync } from "node:fs";
import vm from "node:vm";
import test from "node:test";
import assert from "node:assert/strict";

const source = readFileSync(new URL("../src/components/agents/BackupRestoreDialog.vue", import.meta.url), "utf8")
  .split("<script setup>")[1].split("</script>")[0].replace(/^import .*?;\n/gms, "");
const tick = () => new Promise(resolve => setImmediate(resolve));

function setup(inspect = async () => ({ files: null, total: 0 })) {
  const calls = [], restored = [], emitted = [];
  let cleanup;
  const context = {
    AbortController, TextDecoder, Uint8Array, atob,
    ref: value => ({ value }), defineProps: () => ({ run: { id: 17 } }),
    defineEmits: () => name => emitted.push(name),
    onMounted() {}, onBeforeUnmount: fn => { cleanup = fn; },
    window: { confirm: () => true }, notifySuccess() {},
    inspectBackupRun: (id, body, signal) => { calls.push({ id, body, signal }); return inspect(body, signal); },
    restoreBackupRun: async (id, body) => { restored.push({ id, body }); },
  };
  vm.createContext(context);
  vm.runInContext(source + "\nthis.state = { source, query, files, selected, destination, pages, offset, error, previewPath, previewText, previewTruncated, loadFiles, search, nextPage, previousPage, changeSource, previewFile, restoreSelected };", context);
  return { ...context.state, calls, restored, emitted, cleanup: () => cleanup() };
}

test("snapshot list uses actual page lengths and sends only selected paths to restore", async () => {
  const s = setup(async body => ({ files: [{ path: `C:\\Daten\\file-${body.offset}.txt`, size: 10 }], total: 3 }));
  await s.loadFiles();
  assert.equal(s.calls[0].id, 17);
  assert.equal(s.calls[0].body.operation, "list");
  s.selected.value = [s.files.value[0].path];
  s.nextPage(); await tick();
  assert.equal(s.calls[1].body.offset, 1);
  s.selected.value.push(s.files.value[0].path);
  s.previousPage(); await tick();
  assert.equal(s.calls[2].body.offset, 0);
  s.destination.value = " D:\\Restore ";
  await s.restoreSelected();
  assert.deepEqual(JSON.parse(JSON.stringify(s.restored)), [{ id: 17, body: {
    source: "primary", paths: ["C:\\Daten\\file-0.txt", "C:\\Daten\\file-1.txt"], destination: "D:\\Restore",
  } }]);
  assert.deepEqual(s.emitted, ["close"]);
});

test("empty selection never starts a full restore and a different copy clears selection", async () => {
  const s = setup();
  await s.restoreSelected();
  assert.equal(s.restored.length, 0);
  s.selected.value = ["/data/private.txt"];
  s.source.value = "replica";
  s.changeSource(); await tick();
  assert.equal(s.selected.value.length, 0);
  assert.equal(s.calls[0].body.source, "replica");
  assert.equal(s.files.value.length, 0);
  await s.restoreSelected();
  assert.equal(s.restored.length, 0);
  await s.restoreSelected(true);
  assert.equal(s.restored.length, 1);
  assert.equal(s.restored[0].body.paths.length, 0);
  assert.equal(s.restored[0].body.source, "replica");
});

test("request cancellation is silent and timeouts retain their original message", async () => {
  const boot = readFileSync(new URL("../src/boot/axios.js", import.meta.url), "utf8")
    .replace(/^import .*;\n/gm, "").replace("export default function", "function boot").replace(/export /g, "");
  let reject;
  const messages = [];
  const context = {
    axios: { defaults: {}, isCancel: err => err.code === "ERR_CANCELED", interceptors: {
      request: { use() {} }, response: { use: (_, fail) => { reject = fail; } },
    } }, Notify: { create: message => messages.push(message) },
  };
  vm.createContext(context);
  vm.runInContext(boot + ";boot({app:{config:{globalProperties:{}}},router:{}});", context);
  await assert.rejects(reject({ code: "ERR_CANCELED", message: "canceled" }));
  assert.equal(messages.length, 0);
  await assert.rejects(reject({ code: "ECONNABORTED", message: "timeout" }), err => err.message === "timeout");
  assert.equal(messages[0].message, "timeout");
});

test("new search and dialog disposal discard stale responses", async () => {
  const pending = [];
  const s = setup(() => new Promise(resolve => pending.push(resolve)));
  const first = s.loadFiles();
  s.query.value = "invoice"; s.search();
  pending[1]({ files: [{ path: "/invoice.txt" }], total: 1 }); await tick();
  pending[0]({ files: [{ path: "/old.txt" }], total: 1 }); await first;
  assert.equal(s.files.value[0].path, "/invoice.txt");
  assert.equal(s.calls[1].body.query, "invoice");
  assert.equal(s.calls[0].signal.aborted, true);
  s.cleanup();
  assert.equal(s.calls[1].signal.aborted, true);
});

test("preview decodes text without rendering markup and reports offline agents", async () => {
  const html = '<script>alert("backup")</script> ä';
  const s = setup(async body => {
    if (body.operation === "list") throw { response: { data: { detail: "Quell-Agent antwortet nicht." } } };
    return { mime: "text/html; charset=utf-8", data: Buffer.from(html).toString("base64"), size: 900000, eof: false };
  });
  await s.previewFile({ path: "/saved.html" });
  assert.equal(s.previewText.value, html);
  assert.equal(s.previewTruncated.value, true);
  assert.equal(s.calls[0].body.path, "/saved.html");
  assert.equal(s.calls[0].body.offset, 0);
  await s.loadFiles();
  assert.equal(s.error.value, "Quell-Agent antwortet nicht.");
});

test("backup API forwards inspect and restore arguments", async () => {
  const apiSource = readFileSync(new URL("../src/api/qdtBackup.js", import.meta.url), "utf8")
    .replace(/^import .*;\n/gm, "").replace(/export /g, "");
  const calls = [];
  const context = { axios: { post: async (...args) => { calls.push(args); return { data: { ok: true } }; } } };
  vm.createContext(context);
  vm.runInContext(apiSource, context);
  const signal = new AbortController().signal;
  await context.inspectBackupRun(17, { operation: "list" }, signal);
  await context.restoreBackupRun(17, { paths: ["/chosen.txt"] });
  assert.equal(calls[0][0], "/qdt_backup/runs/17/inspect/");
  assert.equal(calls[0][2].signal, signal);
  assert.equal(calls[1][0], "/qdt_backup/runs/17/restore/");
  assert.deepEqual(calls[1][1], { paths: ["/chosen.txt"] });
});
