import { readFileSync } from "node:fs";
import test from "node:test";
import assert from "node:assert/strict";
const source = readFileSync(new URL("../src/utils/dataTable.js", import.meta.url), "utf8");
const { toColumnDefs, resolvePageSize, pageSizeLabel, selectedRows, selectionState, displayValue, columnValue } =
  await import("data:text/javascript;base64," + Buffer.from(source).toString("base64"));

const columns = [
  { name: "hostname", label: "Gerät" },
  { name: "site", label: "Standort", field: (row) => row.site?.name, align: "left" },
  { name: "size", label: "Größe", align: "right", format: (value) => `${value} B` },
  { name: "actions", label: "", sortable: false, searchable: false },
];
const row = { hostname: "SRV01", site: { name: "Zentrale" }, size: 42 };

test("quasar columns keep their field, alignment and sortability", () => {
  const defs = toColumnDefs(columns);
  assert.deepEqual(defs.map((d) => d.id), ["hostname", "site", "size", "actions"]);
  assert.equal(defs[0].accessorFn(row), "SRV01");
  // A field function is as valid as a field name, exactly as before.
  assert.equal(defs[1].accessorFn(row), "Zentrale");
  assert.equal(defs[2].meta.align, "right");
  assert.equal(defs[0].enableSorting, true);
  assert.equal(defs[3].enableSorting, false);
  assert.equal(defs[3].enableGlobalFilter, false);
});

test("a page size of zero means every row on one page", () => {
  assert.equal(resolvePageSize(0, 137), 137);
  assert.equal(resolvePageSize(0, 0), 1, "an empty table still needs a positive page size");
  assert.equal(resolvePageSize(25, 137), 25);
  assert.equal(resolvePageSize("50", 137), 50);
  assert.equal(resolvePageSize(undefined, 7), 7);
  assert.equal(resolvePageSize(-5, 7), 7);
  assert.equal(pageSizeLabel(0), "Alle");
  assert.equal(pageSizeLabel(25), "25");
});

test("selection survives the trip to row ids and back", () => {
  const rows = [{ id: 1 }, { id: 2 }, { id: 3 }];
  const state = selectionState([rows[2], rows[0]], "id");
  assert.deepEqual(state, { 3: true, 1: true });
  // Row order follows the table, not the click order.
  assert.deepEqual(selectedRows(state, rows, "id"), [rows[0], rows[2]]);
  assert.deepEqual(selectedRows({ 2: false }, rows, "id"), []);
  assert.deepEqual(selectedRows({}, rows, "id"), []);
  assert.deepEqual(selectionState([{ id: null }, {}], "id"), {});
  // Numeric and string keys must match, since ids travel as strings.
  assert.deepEqual(selectedRows({ "2": true }, rows, "id"), [rows[1]]);
});

test("empty values read as a dash, formatters keep their output", () => {
  assert.equal(displayValue(columns[0], row), "SRV01");
  assert.equal(displayValue(columns[2], row), "42 B");
  assert.equal(displayValue(columns[0], { hostname: "" }), "–");
  assert.equal(displayValue(columns[0], { hostname: null }), "–");
  assert.equal(displayValue(columns[0], {}), "–");
  assert.equal(displayValue({ name: "zero" }, { zero: 0 }), 0, "zero is a value, not a gap");
  assert.equal(columnValue({ name: "missing" }, undefined), undefined);
});
