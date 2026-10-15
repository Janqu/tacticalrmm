import { readFileSync } from "node:fs";
import test from "node:test";
import assert from "node:assert/strict";
const source = readFileSync(new URL("../src/utils/backupOverview.js", import.meta.url), "utf8");
const { backupDayState, backupDayLabel, backupRunHealth } = await import("data:text/javascript;base64," + Buffer.from(source).toString("base64"));

test("daily stripes preserve the worst result and distinguish missing runs", () => {
  assert.equal(backupDayState(), "empty");
  assert.equal(backupDayLabel(), "Kein Lauf aufgezeichnet");
  for (const [day, expected] of [
    [{ success: 8 }, "success"], [{ success: 8, active: 1 }, "active"],
    [{ success: 8, warning: 1, active: 1 }, "warning"],
    [{ success: 8, warning: 1, failed: 1 }, "failed"],
  ]) assert.equal(backupDayState(day), expected);
  assert.match(backupDayLabel({ success: 8, failed: 1 }), /8 Erfolgreich.*1 Fehler/);
});

test("completed runs with partial failures are yellow, never green", () => {
  for (const warning of [{ error: "warning" }, { replica_status: "failed" }, { replica_error: "copy failed" }, { hook_results: [{ status: "failed" }] }, { log_tail: "2 Pfade übersprungen" }]) {
    assert.equal(backupRunHealth({ status: "success", ...warning }), "warning");
  }
  for (const [status, expected] of [["success", "success"], ["failed", "failed"], ["canceled", "warning"], ["queued", "active"], ["running", "active"], ["unknown", "warning"]]) assert.equal(backupRunHealth({ status }), expected);
});
