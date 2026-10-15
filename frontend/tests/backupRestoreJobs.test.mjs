import { readFileSync } from "node:fs";
import vm from "node:vm";
import test from "node:test";
import assert from "node:assert/strict";

const source = readFileSync(new URL("../src/components/agents/BackupRestoreJobs.vue", import.meta.url), "utf8");
const fn = (name) => source.match(new RegExp(`(?:async )?function ${name}\\([^]*?\\n\\}`))[0];
const context = vm.createContext({});
for (const name of ["isActive", "megabytes", "message"]) vm.runInContext(fn(name), context);
const call = (expression, value) => {
  context.value = value;
  return vm.runInContext(expression, context);
};

test("only queued and running restores can be cancelled", () => {
  for (const status of ["queued", "running"]) {
    assert.equal(call("isActive(value)", { status }), true, status);
  }
  for (const status of ["success", "failed", "canceled", "", undefined]) {
    assert.equal(call("isActive(value)", { status }), false, String(status));
  }
});

test("restored volume is reported in MiB and tolerates missing counters", () => {
  for (const [bytes, expected] of [[0, "0.0"], [1048576, "1.0"], [1572864, "1.5"], [null, "0.0"], ["abc", "0.0"]]) {
    assert.equal(call("megabytes(value)", bytes), expected, String(bytes));
  }
});

test("API errors are shown with their server message, not a generic one", () => {
  assert.equal(call("message(value)", { response: { data: "Agent antwortet nicht." } }), "Agent antwortet nicht.");
  assert.equal(call("message(value)", { response: { data: { detail: "Keine Zweitkopie." } } }), "Keine Zweitkopie.");
  assert.equal(call("message(value)", { message: "Network Error" }), "Network Error");
  assert.equal(call("message(value)", {}), "Status nicht erreichbar.");
});
