import test from "node:test";
import assert from "node:assert/strict";
import { technicalGroups } from "../src/utils/inventoryView.mjs";
test("switch details belong to network and preserve exact counters", () => {
  const groups = technicalGroups({
    "Switch · Datenstand": "2026-09-19",
    "Interface 47 · Empfangen (Bytes, Zähler)": "18446744073709551615",
    "PoE 1/7 · Versorgung": "Versorgt",
  });
  assert.ok(groups.every((group) => group.category === "Netzwerk"));
  assert.equal(groups[1].rows[0].value, "18446744073709551615");
});
