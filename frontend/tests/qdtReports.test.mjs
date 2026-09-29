import { readFile } from "node:fs/promises";
import assert from "node:assert/strict";
import test from "node:test";

// The application uses Vite ESM in a package without type: module.
const source = await readFile(new URL("../src/utils/qdtReports.js", import.meta.url));
const { csvContent, reportAgents, recommendations } = await import(
  `data:text/javascript;base64,${source.toString("base64")}`
);

test("incident reports include failed checks and alerts on online devices", () => {
  const agents = [
    { status: "online", checks: { failing: 0 }, open_alerts: 0 },
    { status: "online", checks: { failing: 1 }, open_alerts: 0 },
    { status: "online", checks: { failing: 0 }, open_alerts: 1 },
    { status: "overdue", checks: { failing: 0 }, open_alerts: 0 },
  ];
  assert.deepEqual(reportAgents({ agents }, "issues"), agents.slice(1));
  assert.deepEqual(reportAgents({ agents }, "inventory"), agents);
  assert.deepEqual(reportAgents(null, "health"), []);
});

test("CSV preserves quotes and multiline text while neutralizing formulas", () => {
  const result = csvContent(["Name", "Text"], [
    ["=1+1", 'a"b\nc'],
    ["  @SUM(A1)", "ü"],
    ["\t-1", null],
  ]);
  assert.ok(result.startsWith('\ufeff"Name";"Text"\r\n'));
  assert.ok(result.includes('"\'=1+1"'));
  assert.ok(result.includes('"\'  @SUM(A1)"'));
  assert.ok(result.includes('"\'\t-1";""'));
  assert.ok(result.includes('"a""b\nc"'));
});

test("recommendations omit zero counts and prioritize overdue devices", () => {
  const result = recommendations({ summary: {
    overdue: 1, checks_failing: 0, open_alerts: 0, patches_pending: 3,
    patches_missing: 0, needs_reboot: 0, offline: 0,
  } });
  assert.equal(result.length, 2);
  assert.equal(result[0].severity, "negative");
  assert.equal(result[1].count, 3);
});
