<script setup lang="ts">
import { computed, ref, type HTMLAttributes } from "vue";
import {
  ComboboxAnchor,
  ComboboxContent,
  ComboboxEmpty,
  ComboboxInput,
  ComboboxItem,
  ComboboxItemIndicator,
  ComboboxPortal,
  ComboboxRoot,
  ComboboxTrigger,
  ComboboxViewport,
  SelectContent,
  SelectIcon,
  SelectItem,
  SelectItemIndicator,
  SelectItemText,
  SelectPortal,
  SelectRoot,
  SelectTrigger,
  SelectValue,
  SelectViewport,
} from "reka-ui";
import { Check, ChevronDown, Search } from "lucide-vue-next";
import { filterOptions } from "@/utils/selectOptions";
import { cn } from "@/lib/utils";

type OptionObject = { label: string; value: string | number | null; disabled?: boolean };
type Option = OptionObject | string | number;

const props = defineProps<{
  modelValue?: string | number | null;
  options?: Option[];
  placeholder?: string;
  disabled?: boolean;
  // Undefined means "decide by length": a timezone list needs a search field,
  // a three-way choice does not. Pass false to force the plain list.
  searchable?: boolean;
  searchPlaceholder?: string;
  class?: HTMLAttributes["class"];
  contentClass?: HTMLAttributes["class"];
}>();

const emit = defineEmits<{ "update:modelValue": [value: string | number | null] }>();

// An empty string is a legitimate option in this codebase ("Aus", "Keine
// Zweitkopie"), but the underlying listbox reads it as "nothing selected", so
// every key travels through this sentinel.
const emptyKey = "__qdt_empty__";
const toKey = (value: unknown) =>
  value === null || value === undefined || value === "" ? emptyKey : String(value);

const entries = computed<OptionObject[]>(() =>
  (props.options ?? []).map((option) =>
    typeof option === "object" && option !== null
      ? { label: String(option.label), value: option.value, disabled: option.disabled }
      : { label: String(option), value: option },
  ),
);

const selected = computed(() => toKey(props.modelValue));
const selectedLabel = computed(
  () => entries.value.find((entry) => toKey(entry.value) === selected.value)?.label ?? "",
);

function onUpdate(key: unknown) {
  const wanted = Array.isArray(key) ? String(key[0] ?? "") : String(key ?? "");
  const match = entries.value.find((entry) => toKey(entry.value) === wanted);
  emit("update:modelValue", match ? match.value : null);
}

const searchThreshold = 10;
const searchEnabled = computed(() => props.searchable ?? entries.value.length >= searchThreshold);
const query = ref("");
const matches = computed(() => filterOptions(entries.value, query.value));

function onOpenChange(open: boolean) {
  // A stale query would hide the current value the next time it opens.
  if (!open) query.value = "";
}
</script>

<template>
  <ComboboxRoot
    v-if="searchEnabled"
    :model-value="selected"
    :disabled="disabled"
    :ignore-filter="true"
    @update:model-value="onUpdate"
    @update:open="onOpenChange"
  >
    <ComboboxAnchor as-child>
      <ComboboxTrigger
        :class="
          cn(
            'flex h-9 w-full items-center justify-between gap-2 rounded-md border border-input bg-background px-3 py-1 text-sm shadow-xs transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50',
            props.class,
          )
        "
      >
        <span class="truncate text-left">{{ selectedLabel || placeholder || "" }}</span>
        <ChevronDown class="h-4 w-4 shrink-0 opacity-60" />
      </ComboboxTrigger>
    </ComboboxAnchor>
    <ComboboxPortal>
      <ComboboxContent
        position="popper"
        :side-offset="4"
        :class="
          cn(
            'z-[7000] max-h-80 w-[var(--reka-combobox-trigger-width)] min-w-48 overflow-hidden rounded-md border bg-popover text-popover-foreground shadow-md',
            contentClass,
          )
        "
      >
        <div class="flex items-center gap-2 border-b px-2">
          <Search class="h-4 w-4 shrink-0 opacity-60" />
          <ComboboxInput
            v-model="query"
            class="h-9 w-full bg-transparent text-sm outline-none placeholder:text-muted-foreground"
            :placeholder="searchPlaceholder ?? 'Suchen …'"
          />
        </div>
        <ComboboxViewport class="max-h-64 overflow-auto p-1">
          <ComboboxEmpty class="px-2 py-3 text-center text-sm text-muted-foreground">
            Kein Treffer
          </ComboboxEmpty>
          <ComboboxItem
            v-for="entry in matches"
            :key="toKey(entry.value)"
            :value="toKey(entry.value)"
            :disabled="entry.disabled"
            class="relative flex w-full cursor-pointer select-none items-center gap-2 rounded-sm py-1.5 pl-7 pr-2 text-sm outline-none data-[disabled]:pointer-events-none data-[disabled]:opacity-50 data-[highlighted]:bg-accent data-[highlighted]:text-accent-foreground"
          >
            <ComboboxItemIndicator class="absolute left-2 flex h-4 w-4 items-center justify-center">
              <Check class="h-4 w-4" />
            </ComboboxItemIndicator>
            <span class="truncate">{{ entry.label }}</span>
          </ComboboxItem>
        </ComboboxViewport>
      </ComboboxContent>
    </ComboboxPortal>
  </ComboboxRoot>
  <SelectRoot v-else :model-value="selected" :disabled="disabled" @update:model-value="onUpdate">
    <SelectTrigger
      :class="
        cn(
          'flex h-9 w-full items-center justify-between gap-2 rounded-md border border-input bg-background px-3 py-1 text-sm shadow-xs transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50',
          props.class,
        )
      "
    >
      <SelectValue :placeholder="placeholder ?? ''">
        <span class="truncate text-left">{{ selectedLabel || placeholder || "" }}</span>
      </SelectValue>
      <SelectIcon>
        <ChevronDown class="h-4 w-4 shrink-0 opacity-60" />
      </SelectIcon>
    </SelectTrigger>
    <SelectPortal>
      <SelectContent
        position="popper"
        :side-offset="4"
        :class="
          cn(
            'z-[7000] max-h-72 min-w-[var(--reka-select-trigger-width)] overflow-hidden rounded-md border bg-popover text-popover-foreground shadow-md',
            contentClass,
          )
        "
      >
        <SelectViewport class="p-1">
          <SelectItem
            v-for="entry in entries"
            :key="toKey(entry.value)"
            :value="toKey(entry.value)"
            :disabled="entry.disabled"
            class="relative flex w-full cursor-pointer select-none items-center gap-2 rounded-sm py-1.5 pl-7 pr-2 text-sm outline-none data-[disabled]:pointer-events-none data-[disabled]:opacity-50 data-[highlighted]:bg-accent data-[highlighted]:text-accent-foreground"
          >
            <SelectItemIndicator class="absolute left-2 flex h-4 w-4 items-center justify-center">
              <Check class="h-4 w-4" />
            </SelectItemIndicator>
            <SelectItemText>{{ entry.label }}</SelectItemText>
          </SelectItem>
        </SelectViewport>
      </SelectContent>
    </SelectPortal>
  </SelectRoot>
</template>
