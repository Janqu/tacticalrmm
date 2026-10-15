import { readFileSync } from "node:fs";
import vm from "node:vm";
import test from "node:test";
import assert from "node:assert/strict";

const source = readFileSync(new URL("../src/components/agents/BackupRestoreDialog.vue", import.meta.url), "utf8")
  .split("<script setup>")[1].split("</script>")[0].replace(/^import .*?;\n/gms, "");
const tick = () => new Promise(resolve => setImmediate(resolve));
const plain = (value) => JSON.parse(JSON.stringify(value));

function setup(inspect = async () => ({ files: null, total: 0 }), run = { id: 17 }, agents = []) {
  const calls = [], restored = [], emitted = [], keyCalls = [];
  let cleanup;
  const context = {
    AbortController, TextDecoder, Uint8Array, atob,
    ref: value => ({ value }), defineProps: () => ({ run }),
    // Lazy getter is enough for the derived option lists under test.
    computed: (getter) => ({ get value() { return getter(); } }),
    defineEmits: () => name => emitted.push(name),
    defineExpose() {},
    onMounted() {}, onBeforeUnmount: fn => { cleanup = fn; },
    window: { confirm: () => true }, notifySuccess() {},
    inspectBackupRun: (id, body, signal) => { calls.push({ id, body, signal }); return inspect(body, signal); },
    restoreBackupRun: async (id, body) => { restored.push({ id, body }); },
    fetchBackupRecoveryAgents: async () => agents,
    backupProfileKey: async (profile, body) => { keyCalls.push({ profile, body }); },
  };
  vm.createContext(context);
  vm.runInContext(source + "\nthis.state = { source, target, recoveryAgents, query, files, selected, destination, error, keyError, keyMessage, keyPassword, keyPackage, showImport, pages, offset, previewPath, previewText, previewTruncated, loadFiles, search, nextPage, previousPage, changeSource, changeTarget, previewFile, restoreSelected, restoreRequest, loadRecoveryAgents, copyKey, importKey };", context);
  return { ...context.state, calls, restored, emitted, keyCalls, cleanup: () => cleanup() };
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
    source: "primary", target_agent: "", paths: ["C:\\Daten\\file-0.txt", "C:\\Daten\\file-1.txt"], destination: "D:\\Restore",
  } }]);
  // The dialog stays open so the operator sees the restore job status.
  assert.deepEqual(s.emitted, []);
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

test("a recovery agent takes over browsing and restoring, and never lists the source device", async () => {
  const run = { id: 17, profile: 4, agent: "source-agent-id", agent_hostname: "SRV01" };
  const agents = [
    { agent_id: "source-agent-id", hostname: "SRV01", site: "Zentrale" },
    { agent_id: "recovery-agent-id", hostname: "SRV99", site: "Zentrale" },
  ];
  const s = setup(async () => ({ files: [], total: 0 }), run, agents);
  await s.loadRecoveryAgents();
  assert.deepEqual(plain(s.recoveryAgents.value).map((row) => row.agent_id), ["recovery-agent-id"]);

  s.target.value = "recovery-agent-id";
  s.changeTarget(); await tick();
  assert.equal(s.calls.at(-1).body.target_agent, "recovery-agent-id");

  s.selected.value = ["C:\\Daten\\kunde.docx"];
  await s.restoreSelected();
  assert.equal(s.restored.at(-1).body.target_agent, "recovery-agent-id");
  assert.deepEqual(plain(s.restored.at(-1).body.paths), ["C:\\Daten\\kunde.docx"]);
});

test("the restore payload trims the destination and drops the selection for a full restore", () => {
  const s = setup();
  assert.deepEqual(plain(s.restoreRequest({ source: "", target: "", paths: ["/a"], destination: "  /ziel  " })), {
    source: "primary", target_agent: "", paths: ["/a"], destination: "/ziel",
  });
  assert.deepEqual(plain(s.restoreRequest({ source: "replica", target: "agent", paths: ["/a"], destination: "", all: true })), {
    source: "replica", target_agent: "agent", paths: [], destination: "",
  });
});

test("the backup key reaches the target device by copy or by importing the recovery file", async () => {
  const run = { id: 17, profile: 4, agent: "source-agent-id" };
  const s = setup(async () => ({ files: [], total: 0 }), run, []);
  s.target.value = "recovery-agent-id";

  await s.copyKey();
  assert.deepEqual(plain(s.keyCalls.at(-1)), { profile: 4, body: { operation: "copy", target_agent: "recovery-agent-id" } });

  // Too short a password must never reach the API.
  s.keyPassword.value = "kurz";
  await s.importKey();
  assert.equal(s.keyCalls.length, 1);

  s.keyPassword.value = "ausreichend-langes-kennwort";
  s.keyPackage.value = "  sealed-package  ";
  await s.importKey();
  assert.deepEqual(plain(s.keyCalls.at(-1)), { profile: 4, body: {
    operation: "import", target_agent: "recovery-agent-id", password: "ausreichend-langes-kennwort", package: "sealed-package",
  } });
  assert.equal(s.keyPassword.value, "");
  assert.equal(s.showImport.value, false);
});
