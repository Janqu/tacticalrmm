import { readFileSync } from "node:fs";
import test from "node:test";
import assert from "node:assert/strict";
const source = readFileSync(new URL("../src/utils/selectOptions.js", import.meta.url), "utf8");
const { matchOption, filterOptions } = await import(
  "data:text/javascript;base64," + Buffer.from(source).toString("base64")
);

const zones = [
  { label: "UTC", value: "UTC" },
  { label: "Europe/Berlin", value: "Europe/Berlin" },
  { label: "Europe/Zurich", value: "Europe/Zurich" },
  { label: "America/New_York", value: "America/New_York" },
];

test("an empty query keeps every option", () => {
  assert.equal(filterOptions(zones, "").length, 4);
  assert.equal(filterOptions(zones, "   ").length, 4);
  assert.equal(filterOptions(zones, null).length, 4);
  assert.equal(matchOption("UTC", ""), true);
});

test("matching ignores case and accents", () => {
  assert.equal(matchOption("Europe/Zurich", "ZURICH"), true);
  assert.equal(matchOption("Zürich", "zurich"), true, "an umlaut must not hide the entry");
  assert.equal(matchOption("Europe/Berlin", "münchen"), false);
});

test("terms may be typed in any order", () => {
  assert.deepEqual(filterOptions(zones, "berlin eu").map((z) => z.value), ["Europe/Berlin"]);
  assert.deepEqual(filterOptions(zones, "eu berlin").map((z) => z.value), ["Europe/Berlin"]);
  assert.deepEqual(filterOptions(zones, "europe").map((z) => z.value), ["Europe/Berlin", "Europe/Zurich"]);
  assert.deepEqual(filterOptions(zones, "york america").map((z) => z.value), ["America/New_York"]);
});

test("no match returns nothing rather than everything", () => {
  assert.deepEqual(filterOptions(zones, "antarktis"), []);
  assert.deepEqual(filterOptions([], "x"), []);
  assert.deepEqual(filterOptions(undefined, "x"), []);
  // An option without a label must not throw, it simply does not match.
  assert.deepEqual(filterOptions([{ value: 1 }], "x"), []);
});
