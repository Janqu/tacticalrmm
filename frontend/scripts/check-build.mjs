import { readFileSync, readdirSync } from "node:fs";
import assert from "node:assert/strict";

const dist = new URL("../dist/", import.meta.url);
const css = readdirSync(dist).filter(name => name.endsWith(".css"))
  .map(name => readFileSync(new URL(name, dist), "utf8")).join("\n");
for (const value of [".bg-background", ".inline-flex", ".text-foreground", "Inter Variable", "JetBrains Mono Variable"]) {
  assert.ok(css.includes(value), `Built CSS is missing ${value}`);
}
assert.match(readFileSync(new URL("index.html", dist), "utf8"), /<title>QDT RMM<\/title>/);
assert.match(readFileSync(new URL("env-config.js", dist), "utf8"), /window\.location\.origin/);
console.log("QDT build: branding, runtime API config, Tailwind utilities and fonts verified");
