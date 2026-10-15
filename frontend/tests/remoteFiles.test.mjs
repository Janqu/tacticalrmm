import { readFileSync } from "node:fs";
import vm from "node:vm";
import test from "node:test";
import assert from "node:assert/strict";

const source = readFileSync(new URL("../src/views/RemoteBackground.vue", import.meta.url), "utf8");
const apiSource = readFileSync(new URL("../src/api/agents.js", import.meta.url), "utf8");
const fn = (name) => source.match(new RegExp(`(?:async )?function ${name}\\([^]*?\\n    \\}`))[0].replace(/^    /gm, "");
const deferred = () => {
  let resolve, reject;
  const promise = new Promise((done, fail) => { resolve = done; reject = fail; });
  return { promise, resolve, reject };
};

test("remote file browser sorts directories first and formats sizes", () => {
  const context = vm.createContext({});
  vm.runInContext(`${fn("formatFileSize")}\n${fn("fileMeta")}\n${fn("sortFileEntries")}`, context);
  const entries = [
    { name: "z.txt", type: "file", size: 1024 },
    { name: "a", type: "dir" },
    { name: "b.txt", size: 1536 },
  ];
  context.entries = entries;
  const sorted = vm.runInContext("sortFileEntries(entries)", context);
  assert.deepEqual(JSON.parse(JSON.stringify(sorted.map((entry) => entry.name))), ["a", "b.txt", "z.txt"]);
  assert.equal(vm.runInContext("fileMeta(entries[0])", context), "1.0 KiB");
  assert.equal(vm.runInContext("fileMeta(entries[2])", context), "1.5 KiB");
});

test("late remote file browse responses cannot replace the current path", async () => {
  const old = deferred();
  const current = deferred();
  let count = 0;
  const context = {
    filesRequest: 0,
    params: { agent_id: "agent-a" },
    filesLoading: { value: false },
    filesError: { value: "" },
    filePath: { value: "" },
    fileParent: { value: "" },
    fileEntries: { value: [] },
    fetchAgentFiles: () => (++count === 1 ? old.promise : current.promise),
  };
  vm.createContext(context);
  vm.runInContext(`${fn("sortFileEntries")}\n${fn("browseFiles")}`, context);
  const first = vm.runInContext(`browseFiles("/old")`, context);
  const second = vm.runInContext(`browseFiles("/new")`, context);
  old.resolve({ path: "/old", entries: [{ name: "old" }] });
  await first;
  assert.equal(context.filesLoading.value, true);
  assert.equal(context.filePath.value, "");
  current.resolve({ path: "/new", parent: "/", entries: [{ name: "new" }] });
  await second;
  assert.equal(context.filesLoading.value, false);
  assert.equal(context.filePath.value, "/new");
  assert.equal(context.fileEntries.value[0].name, "new");
});

test("remote upload sends sequential chunks, finishes, and refreshes", async () => {
  const chunks = [];
  let refreshed = "";
  let started;
  const input = {
    files: [{ name: "large.bin", size: 600000, slice: (start, end) => ({ start, end }) }],
    value: "selected",
  };
  const context = {
    params: { agent_id: "agent-a" },
    filePath: { value: "/tmp" },
    filesError: { value: "old" },
    transferBusy: { value: false },
    transferProgress: { value: null },
    transferStatus: { value: "" },
    startAgentFileUpload: async (_agent, payload) => {
      started = payload;
      return { transfer_id: "transfer-1" };
    },
    uploadAgentFileChunk: async (_agent, _transfer, offset, chunk) => chunks.push({ offset, chunk }),
    finishAgentFileUpload: async () => {},
    abortAgentFileUpload: async () => assert.fail("successful upload must not abort"),
    browseFiles: async (path) => { refreshed = path; },
  };
  vm.createContext(context);
  vm.runInContext(`${fn("transferError")}\n${fn("uploadFile")}`, context);
  await vm.runInContext("uploadFile({ target: input })", Object.assign(context, { input }));
  assert.equal(input.value, "");
  assert.deepEqual(JSON.parse(JSON.stringify(started)), {
    directory: "/tmp",
    name: "large.bin",
    size: 600000,
  });
  assert.deepEqual(chunks, [
    { offset: 0, chunk: { start: 0, end: 262144 } },
    { offset: 262144, chunk: { start: 262144, end: 524288 } },
    { offset: 524288, chunk: { start: 524288, end: 786432 } },
  ]);
  assert.equal(refreshed, "/tmp");
  assert.equal(context.transferBusy.value, false);
  assert.equal(context.transferProgress.value, null);
});

test("failed remote upload aborts and clears transfer state", async () => {
  let aborted = "";
  const context = {
    params: { agent_id: "agent-a" },
    filePath: { value: "/tmp" },
    filesError: { value: "" },
    transferBusy: { value: false },
    transferProgress: { value: null },
    transferStatus: { value: "" },
    startAgentFileUpload: async () => ({ transfer_id: "transfer-2" }),
    uploadAgentFileChunk: async () => { throw new Error("offline"); },
    finishAgentFileUpload: async () => {},
    abortAgentFileUpload: async (_agent, transfer) => { aborted = transfer; },
    browseFiles: async () => {},
    input: { files: [{ name: "x", size: 1, slice: () => ({}) }], value: "x" },
  };
  vm.createContext(context);
  vm.runInContext(`${fn("transferError")}\n${fn("uploadFile")}`, context);
  await vm.runInContext("uploadFile({ target: input })", context);
  assert.equal(aborted, "transfer-2");
  assert.equal(context.filesError.value, "Datei konnte nicht hochgeladen werden.");
  assert.equal(context.transferBusy.value, false);
});

test("remote download uses a same-origin one-time URL and removes its link", async () => {
  let clicked = false;
  let removed = false;
  const link = { click: () => { clicked = true; }, remove: () => { removed = true; } };
  const context = {
    params: { agent_id: "agent-a" },
    filesError: { value: "" },
    transferBusy: { value: false },
    transferProgress: { value: null },
    transferStatus: { value: "" },
    createAgentFileDownload: async () => ({ url: "/agents/agent-a/files/download/ticket/" }),
    getBaseUrl: () => "https://rmm.example/api",
    URL,
    window: { location: { origin: "https://rmm.example" } },
    document: { createElement: () => link, body: { appendChild: () => {} } },
    entry: { name: "report.zip", path: "/tmp/report.zip" },
  };
  vm.createContext(context);
  vm.runInContext(`${fn("transferError")}\n${fn("downloadFile")}`, context);
  await vm.runInContext("downloadFile(entry)", context);
  assert.equal(link.href, "https://rmm.example/api/agents/agent-a/files/download/ticket/");
  assert.equal(link.download, "report.zip");
  assert.equal(clicked, true);
  assert.equal(removed, true);
  assert.equal(context.transferBusy.value, false);
});

test("remote file API uses ticket downloads and bounded upload chunks", () => {
  assert.match(apiSource, /files\/download\/`, \{\s*path,/);
  assert.match(apiSource, /files\/upload\/start\//);
  assert.match(apiSource, /files\/upload\/\$\{encodeURIComponent\(transfer_id\)\}\/chunk\//);
  assert.match(apiSource, /"X-File-Offset": offset/);
  assert.match(apiSource, /files\/upload\/\$\{encodeURIComponent\(transfer_id\)\}\/finish\//);
});

test("remote file mutations refresh the current directory and clear busy state", async () => {
  let called = false;
  let refreshed = "";
  const context = {
    transferBusy: { value: false },
    filesError: { value: "old" },
    filePath: { value: "/work" },
    browseFiles: async (path) => { refreshed = path; },
    transferError: () => assert.fail("successful mutation must not fail"),
    request: async () => { called = true; },
  };
  vm.createContext(context);
  vm.runInContext(fn("runFileMutation"), context);
  await vm.runInContext("runFileMutation(request)", context);
  assert.equal(called, true);
  assert.equal(refreshed, "/work");
  assert.equal(context.transferBusy.value, false);
  assert.equal(context.filesError.value, "");
});

test("remote file actions match API contracts and require delete confirmation", () => {
  assert.match(apiSource, /files\/mkdir\/`, \{\s*directory,\s*name,/);
  assert.match(apiSource, /axios\.patch\(`\$\{baseUrl\}\/\$\{agent_id\}\/files\/entry\/`, \{\s*path,\s*new_name,/);
  assert.match(apiSource, /axios\.delete\(`\$\{baseUrl\}\/\$\{agent_id\}\/files\/entry\/`, \{\s*data: \{ path \}/);
  assert.match(source, /Unterstützt werden nur Dateien und leere Ordner\./);
  assert.match(source, /@click\.stop="renameEntry\(entry\)"/);
  assert.match(source, /@click\.stop="deleteEntry\(entry\)"/);
});
