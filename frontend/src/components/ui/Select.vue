<script setup lang="ts">
import { computed, type HTMLAttributes } from "vue";
import {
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
import { Check, ChevronDown } from "lucide-vue-next";
import { cn } from "@/lib/utils";

type OptionObject = { label: string; value: string | number | null; disabled?: boolean };
type Option = OptionObject | string | number;

const props = defineProps<{
  modelValue?: string | number | null;
  options?: Option[];
  placeholder?: string;
  disabled?: boolean;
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
</script>

<template>
  <SelectRoot :model-value="selected" :disabled="disabled" @update:model-value="onUpdate">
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
