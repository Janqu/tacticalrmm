// Translation layer between the Quasar table definitions used across this app
// and TanStack Table. Keeping the column shape ({ name, label, field, align,
// sortable, format }) means the table conversions stay mechanical.

export function columnValue(column, row) {
  const field = column.field ?? column.name;
  return typeof field === "function" ? field(row) : row?.[field];
}

export function toColumnDefs(columns = []) {
  return columns.map((column) => ({
    id: column.name,
    header: column.label ?? column.name,
    accessorFn: (row) => columnValue(column, row),
    enableSorting: column.sortable !== false,
    enableGlobalFilter: column.searchable !== false,
    meta: {
      align: column.align ?? "left",
      format: column.format,
      column,
    },
  }));
}

// Quasar treats 0 as "all rows on one page"; TanStack needs a real page size.
export function resolvePageSize(size, total) {
  const wanted = Number(size);
  if (!Number.isFinite(wanted) || wanted <= 0) return Math.max(1, total);
  return Math.trunc(wanted);
}

export function pageSizeLabel(size) {
  const wanted = Number(size);
  return !Number.isFinite(wanted) || wanted <= 0 ? "Alle" : String(Math.trunc(wanted));
}

// TanStack keeps selection as a map of row id to boolean; callers of the old
// table expect the row objects back, in the order the rows are given.
export function selectedRows(rowSelection = {}, rows = [], rowKey = "id") {
  const wanted = new Set(Object.keys(rowSelection).filter((key) => rowSelection[key]));
  if (!wanted.size) return [];
  return rows.filter((row) => wanted.has(String(row?.[rowKey])));
}

export function selectionState(selected = [], rowKey = "id") {
  const state = {};
  for (const row of selected) {
    const key = row?.[rowKey];
    if (key !== undefined && key !== null) state[String(key)] = true;
  }
  return state;
}

// The displayed value: an explicit format function wins, otherwise the raw
// value, with null, undefined and empty shown as a dash rather than as "null".
export function displayValue(column, row) {
  const value = columnValue(column, row);
  if (typeof column.format === "function") return column.format(value, row);
  return value === null || value === undefined || value === "" ? "–" : value;
}
