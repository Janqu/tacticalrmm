<script setup lang="ts">
import { computed, type HTMLAttributes } from "vue";
import { RadioGroupIndicator, RadioGroupItem, RadioGroupRoot } from "reka-ui";
import { cn } from "@/lib/utils";

type OptionObject = { label: string; value: string | number | null; disabled?: boolean };
type Option = OptionObject | string | number;

const props = defineProps<{
  modelValue?: string | number | null;
  options?: Option[];
  disabled?: boolean;
  // These appear both as a row of choices and as a column in this app.
  orientation?: "horizontal" | "vertical";
  class?: HTMLAttributes["class"];
}>();

const emit = defineEmits<{ "update:modelValue": [value: string | number | null] }>();

// Same sentinel as Select: an empty string is a real choice here ("Aus"), but
// the underlying group reads it as "nothing selected".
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

function onUpdate(key: unknown) {
  const wanted = String(key ?? "");
  const match = entries.value.find((entry) => toKey(entry.value) === wanted);
  emit("update:modelValue", match ? match.value : null);
}
</script>

<template>
  <RadioGroupRoot
    :model-value="toKey(modelValue)"
    :disabled="disabled"
    :orientation="orientation ?? 'vertical'"
    :class="
      cn(
        'flex gap-3',
        (orientation ?? 'vertical') === 'vertical' ? 'flex-col' : 'flex-row flex-wrap items-center',
        props.class,
      )
    "
    @update:model-value="onUpdate"
  >
    <label
      v-for="entry in entries"
      :key="toKey(entry.value)"
      class="flex cursor-pointer items-center gap-2 text-sm"
    >
      <RadioGroupItem
        :value="toKey(entry.value)"
        :disabled="entry.disabled"
        class="flex h-4 w-4 shrink-0 items-center justify-center rounded-full border border-input shadow-xs transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50 data-[state=checked]:border-primary"
      >
        <RadioGroupIndicator class="h-2 w-2 rounded-full bg-primary" />
      </RadioGroupItem>
      <span>{{ entry.label }}</span>
    </label>
  </RadioGroupRoot>
</template>
