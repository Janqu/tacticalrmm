<script setup>
import { computed, ref, watch } from "vue";
import {
  FlexRender,
  getCoreRowModel,
  getFilteredRowModel,
  getPaginationRowModel,
  getSortedRowModel,
  useVueTable,
} from "@tanstack/vue-table";
import { ArrowDown, ArrowUp, ChevronLeft, ChevronRight } from "lucide-vue-next";
import {
  displayValue,
  pageSizeLabel,
  resolvePageSize,
  selectedRows,
  selectionState,
  toColumnDefs,
} from "@/utils/dataTable";
import Checkbox from "@/components/ui/Checkbox.vue";
import Select from "@/components/ui/Select.vue";
import UiButton from "@/components/ui/Button.vue";
import { cn } from "@/lib/utils";

const props = defineProps({
  // Quasar column shape: { name, label, field, align, sortable, format }
  columns: { type: Array, default: () => [] },
  rows: { type: Array, default: () => [] },
  rowKey: { type: String, default: "id" },
  loading: { type: Boolean, default: false },
  filter: { type: String, default: "" },
  pageSize: { type: [Number, String], default: 25 },
  pageSizeOptions: { type: Array, default: () => [10, 25, 50, 100, 0] },
  hidePagination: { type: Boolean, default: false },
  // "single" or "multiple"; anything else means no selection column.
  selection: { type: String, default: "" },
  selected: { type: Array, default: () => [] },
  // Per-row predicate, for tables where some rows must not be selectable at
  // all, such as an already installed update.
  selectableRow: { type: Function, default: null },
  visibleColumns: { type: Array, default: null },
  // Initial sort, the equivalent of the old :pagination="{ sortBy, descending }".
  sortBy: { type: String, default: "" },
  descending: { type: Boolean, default: false },
  dense: { type: Boolean, default: false },
  bordered: { type: Boolean, default: true },
  emptyMessage: { type: String, default: "Keine Daten" },
  // The Quasar tables capped their height (60-75vh) and kept the header in
  // place while scrolling; both were lost with their table-class.
  maxHeight: { type: String, default: "70vh" },
  // String or (row) => string: carries the per-row styling the old tables put
  // on <q-tr>, from a cursor hint to severity colouring.
  rowClass: { type: [String, Function], default: "" },
  class: { type: null, default: "" },
});

const emit = defineEmits(["update:selected", "row-click", "row-dblclick", "row-contextmenu"]);

const sorting = ref(props.sortBy ? [{ id: props.sortBy, desc: props.descending }] : []);
const pagination = ref({
  pageIndex: 0,
  pageSize: resolvePageSize(props.pageSize, props.rows.length),
});
const rowSelection = ref(selectionState(props.selected, props.rowKey));

watch(
  () => props.selected,
  (next) => {
    const wanted = selectionState(next, props.rowKey);
    if (JSON.stringify(wanted) !== JSON.stringify(rowSelection.value)) rowSelection.value = wanted;
  },
  { deep: true },
);

// A shrinking result set must not leave the view on a page that no longer
// exists, which is how "page 4 of 2" with an empty table happens.
watch(
  () => [props.rows.length, props.filter],
  () => {
    pagination.value = { ...pagination.value, pageIndex: 0 };
  },
);

watch(
  () => props.pageSize,
  (next) => {
    pagination.value = { pageIndex: 0, pageSize: resolvePageSize(next, props.rows.length) };
  },
);

const columnDefs = computed(() => toColumnDefs(props.columns));
const columnVisibility = computed(() => {
  if (!props.visibleColumns) return {};
  const state = {};
  for (const column of props.columns) {
    state[column.name] = props.visibleColumns.includes(column.name);
  }
  return state;
});

const table = useVueTable({
  get data() {
    return props.rows;
  },
  get columns() {
    return columnDefs.value;
  },
  getRowId: (row, index) => String(row?.[props.rowKey] ?? index),
  enableRowSelection: (row) => {
    if (props.selection !== "single" && props.selection !== "multiple") return false;
    return props.selectableRow ? props.selectableRow(row.original) === true : true;
  },
  enableMultiRowSelection: () => props.selection === "multiple",
  // Sorting stays two-state, like the binary-state-sort the old tables used.
  enableSortingRemoval: false,
  state: {
    get sorting() {
      return sorting.value;
    },
    get pagination() {
      return pagination.value;
    },
    get rowSelection() {
      return rowSelection.value;
    },
    get globalFilter() {
      return props.filter;
    },
    get columnVisibility() {
      return columnVisibility.value;
    },
  },
  onSortingChange: (updater) => {
    sorting.value = typeof updater === "function" ? updater(sorting.value) : updater;
  },
  onPaginationChange: (updater) => {
    pagination.value = typeof updater === "function" ? updater(pagination.value) : updater;
  },
  onRowSelectionChange: (updater) => {
    rowSelection.value = typeof updater === "function" ? updater(rowSelection.value) : updater;
    emit("update:selected", selectedRows(rowSelection.value, props.rows, props.rowKey));
  },
  getCoreRowModel: getCoreRowModel(),
  getSortedRowModel: getSortedRowModel(),
  getFilteredRowModel: getFilteredRowModel(),
  getPaginationRowModel: getPaginationRowModel(),
});

const visibleRows = computed(() => table.getRowModel().rows);
const total = computed(() => table.getFilteredRowModel().rows.length);
const columnCount = computed(
  () => (table.getVisibleLeafColumns().length || 1) + (props.selection ? 1 : 0),
);
const pageSizeChoices = computed(() =>
  props.pageSizeOptions.map((size) => ({ label: pageSizeLabel(size), value: Number(size) })),
);
const currentPageSize = computed(
  () =>
    props.pageSizeOptions.find(
      (size) => resolvePageSize(size, props.rows.length) === pagination.value.pageSize,
    ) ?? pagination.value.pageSize,
);
const firstShown = computed(() =>
  total.value ? pagination.value.pageIndex * pagination.value.pageSize + 1 : 0,
);
const lastShown = computed(() =>
  Math.min(total.value, firstShown.value + visibleRows.value.length - 1),
);

function changePageSize(size) {
  pagination.value = { pageIndex: 0, pageSize: resolvePageSize(size, props.rows.length) };
}

function rowClasses(row) {
  return typeof props.rowClass === "function" ? props.rowClass(row) : props.rowClass;
}

function alignClass(meta) {
  const align = meta?.align ?? "left";
  if (align === "right") return "text-right tabular-nums";
  if (align === "center") return "text-center";
  return "text-left";
}

function cellText(columnDef, row) {
  return displayValue(columnDef.meta?.column ?? { name: columnDef.id }, row);
}
</script>

<template>
  <div :class="cn('space-y-2', props.class)">
    <slot name="top" />

    <div
      :class="cn('qdt-table-scroll overflow-auto rounded-md', bordered && 'border')"
      :style="maxHeight ? { maxHeight } : undefined"
    >
      <table class="w-full text-sm">
        <thead class="sticky top-0 z-10 bg-muted text-xs text-muted-foreground">
          <tr>
            <th v-if="selection === 'single' || selection === 'multiple'" class="w-10 px-3 py-2">
              <Checkbox
                v-if="selection === 'multiple'"
                aria-label="Alle Zeilen dieser Seite wählen"
                :model-value="table.getIsAllPageRowsSelected()"
                :disabled="!table.getRowModel().rows.some((row) => row.getCanSelect())"
                @update:model-value="(checked) => table.toggleAllPageRowsSelected(checked)"
              />
            </th>
            <th
              v-for="header in table.getHeaderGroups()[0]?.headers ?? []"
              :key="header.id"
              scope="col"
              :class="cn('px-3 py-2 font-medium', alignClass(header.column.columnDef.meta))"
              :aria-sort="
                header.column.getIsSorted() === 'asc'
                  ? 'ascending'
                  : header.column.getIsSorted() === 'desc'
                    ? 'descending'
                    : 'none'
              "
            >
              <!-- A header slot fills the label only: the sort button stays, or a
                   column with custom header markup would lose its sorting. -->
              <button
                v-if="header.column.columnDef.meta?.sortable"
                type="button"
                class="inline-flex items-center gap-1 hover:text-foreground"
                @click="header.column.toggleSorting()"
              >
                <slot :name="`header-${header.column.id}`" :column="header.column.columnDef.meta?.column">
                  <FlexRender :render="header.column.columnDef.header" :props="header.getContext()" />
                </slot>
                <ArrowUp v-if="header.column.getIsSorted() === 'asc'" class="h-3 w-3" />
                <ArrowDown v-else-if="header.column.getIsSorted() === 'desc'" class="h-3 w-3" />
              </button>
              <slot
                v-else
                :name="`header-${header.column.id}`"
                :column="header.column.columnDef.meta?.column"
              >
                <FlexRender :render="header.column.columnDef.header" :props="header.getContext()" />
              </slot>
            </th>
          </tr>
        </thead>
        <tbody class="divide-y">
          <tr v-if="loading">
            <td :colspan="columnCount" class="px-3 py-6 text-center text-muted-foreground" role="status">
              Daten werden geladen …
            </td>
          </tr>
          <tr v-else-if="!visibleRows.length">
            <td :colspan="columnCount" class="px-3 py-6 text-center text-muted-foreground">
              <slot name="empty">{{ emptyMessage }}</slot>
            </td>
          </tr>
          <tr
            v-for="row in visibleRows"
            :key="row.id"
            :class="cn('hover:bg-muted/35', dense ? 'leading-tight' : '', rowClasses(row.original))"
            @click="emit('row-click', row.original)"
            @dblclick="emit('row-dblclick', row.original)"
            @contextmenu="emit('row-contextmenu', row.original)"
          >
            <!-- Row-wide context menus anchor here: a teleporting menu leaves
                 no inline markup, and per-cell copies would be duplicates. -->
            <slot name="row-menu" :row="row.original" />
            <td v-if="selection === 'single' || selection === 'multiple'" class="px-3 py-2" @click.stop>
              <Checkbox
                :aria-label="`Zeile ${row.id} wählen`"
                :model-value="row.getIsSelected()"
                :disabled="!row.getCanSelect()"
                @update:model-value="(checked) => row.toggleSelected(checked)"
              />
            </td>
            <td
              v-for="cell in row.getVisibleCells()"
              :key="cell.id"
              :class="cn(dense ? 'px-3 py-1' : 'px-3 py-2', alignClass(cell.column.columnDef.meta))"
            >
              <slot
                :name="`cell-${cell.column.id}`"
                :row="row.original"
                :value="cell.getValue()"
                :column="cell.column.columnDef.meta?.column"
              >
                {{ cellText(cell.column.columnDef, row.original) }}
              </slot>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <div
      v-if="!hidePagination"
      class="flex flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground"
    >
      <div class="flex items-center gap-2">
        <span>Zeilen</span>
        <Select
          :model-value="currentPageSize"
          :options="pageSizeChoices"
          class="h-8 w-24"
          @update:model-value="changePageSize"
        />
      </div>
      <div class="flex items-center gap-2">
        <span aria-live="polite">{{ firstShown }}–{{ lastShown }} von {{ total }}</span>
        <UiButton
          variant="outline"
          size="icon"
          aria-label="Vorherige Seite"
          :disabled="!table.getCanPreviousPage()"
          @click="table.previousPage()"
        >
          <ChevronLeft class="h-4 w-4" />
        </UiButton>
        <UiButton
          variant="outline"
          size="icon"
          aria-label="Nächste Seite"
          :disabled="!table.getCanNextPage()"
          @click="table.nextPage()"
        >
          <ChevronRight class="h-4 w-4" />
        </UiButton>
      </div>
    </div>
  </div>
</template>
