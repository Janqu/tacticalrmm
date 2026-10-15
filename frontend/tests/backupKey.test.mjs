import { readFileSync } from "node:fs";
import vm from "node:vm";
import test from "node:test";
import assert from "node:assert/strict";

const source = readFileSync(new URL("../src/components/agents/BackupKeyDialog.vue", import.meta.url), "utf8");
const fn = (name) => source.match(new RegExp(`(?:async )?function ${name}\\([^]*?\\n\\}`))[0];
const context = vm.createContext({ TextEncoder });
for (const name of ["passwordProblem", "keyRequest", "keyFileName", "extract"]) vm.runInContext(fn(name), context);
const plain = (value) => JSON.parse(JSON.stringify(value));
const call = (expression, value) => {
  context.value = value;
  return vm.runInContext(expression, context);
};

test("a password nobody can reset is checked for length and for typos", () => {
  assert.match(call("passwordProblem(value, value)", "kurz"), /mindestens 12/);
  assert.match(call("passwordProblem(value[0], value[1])", ["kennwort-zwoelf", "kennwort-anders"]), /nicht überein/);
  assert.equal(call("passwordProblem(value, value)", "kennwort-zwoelf"), "");
  // Length is counted in bytes, exactly like the API limit: six umlauts are
  // twelve bytes and pass, five are ten bytes and do not.
  assert.equal(call("passwordProblem(value, value)", "ä".repeat(6)), "");
  assert.match(call("passwordProblem(value, value)", "ä".repeat(5)), /mindestens 12/);
  assert.match(call("passwordProblem(value, value)", "ä".repeat(513)), /1024 Bytes/);
});

test("the key request names the operation the API expects", () => {
  assert.deepEqual(plain(call("keyRequest(value)", { password: "kennwort-zwoelf" })), {
    operation: "setup",
    password: "kennwort-zwoelf",
  });
  assert.deepEqual(plain(call("keyRequest(value)", { password: "kennwort-zwoelf", exportAgent: "agent-9" })), {
    operation: "export",
    password: "kennwort-zwoelf",
    target_agent: "agent-9",
  });
  assert.deepEqual(plain(call("keyRequest(value)", { operation: "change_password", currentPassword: "alt-kennwort", password: "neu-kennwort" })), {
    operation: "change_password",
    password: "alt-kennwort",
    new_password: "neu-kennwort",
  });
});

test("the exported file name stays a safe file name", () => {
  for (const [name, expected] of [
    ["Default", "qdt-notfallschluessel-Default.txt"],
    ["Kunde / Server C:\\", "qdt-notfallschluessel-Kunde-Server-C.txt"],
    ["../../etc/passwd", "qdt-notfallschluessel-etc-passwd.txt"],
    ["..", "qdt-notfallschluessel-backup.txt"],
    ["", "qdt-notfallschluessel-backup.txt"],
    ["???", "qdt-notfallschluessel-backup.txt"],
  ]) {
    assert.equal(call("keyFileName(value)", name), expected, name);
  }
});

test("server messages survive to the operator", () => {
  assert.equal(call("extract(value)", { response: { data: { detail: "Schlüsseldatei bereits eingerichtet." } } }), "Schlüsseldatei bereits eingerichtet.");
  assert.equal(call("extract(value)", { response: { data: "Originalgerät fehlt." } }), "Originalgerät fehlt.");
  assert.equal(call("extract(value)", {}), "Anfrage fehlgeschlagen.");
});
