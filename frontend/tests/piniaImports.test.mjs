import { readdirSync, readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const { parse } = require("@vue/compiler-sfc");
const { parseForESLint } = require("@typescript-eslint/parser");

function sources(directory) {
  return readdirSync(directory, { withFileTypes: true }).flatMap(entry => {
    const path = `${directory}/${entry.name}`;
    return entry.isDirectory() ? sources(path) : /\.(vue|js|ts)$/.test(entry.name) ? [path] : [];
  });
}

test("Pinia store and Tooltip references are bound in every frontend script", () => {
  const failures = [];
  for (const path of sources(fileURLToPath(new URL("../src", import.meta.url)))) {
    const source = readFileSync(path, "utf8");
    let scripts = [source];
    if (path.endsWith(".vue")) {
      const { descriptor } = parse(source, { filename: path });
      scripts = [descriptor.script?.content, descriptor.scriptSetup?.content].filter(Boolean);
      if (/\$use[A-Z]\w*Store\b/.test(descriptor.template?.content ?? "")) {
        failures.push(`${path}: template invokes a nonexistent $useStore global`);
      }
    }
    for (const script of scripts) {
      const { scopeManager } = parseForESLint(script, { sourceType: "module", ecmaVersion: 2022, range: true });
      for (const reference of scopeManager.globalScope.through) {
        if (/^(use[A-Z]\w*Store|Tooltip|store)$/.test(reference.identifier.name)) {
          failures.push(`${path}: ${reference.identifier.name} is not imported or declared`);
        }
      }
    }
  }
  assert.deepEqual(failures, []);
});
