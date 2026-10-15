<script setup lang="ts">
import { computed, useAttrs, type HTMLAttributes } from "vue";
import { cn } from "@/lib/utils";

const props = defineProps<{
  modelValue?: string | number;
  type?: string;
  placeholder?: string;
  disabled?: boolean;
  required?: boolean;
  readonly?: boolean;
  autocomplete?: string;
  class?: HTMLAttributes["class"];
  // Vue applies v-model modifiers only for native elements; a component has to
  // honour them itself, otherwise v-model.number stores the raw string.
  modelModifiers?: { number?: boolean; trim?: boolean };
}>();

const emit = defineEmits<{
  "update:modelValue": [value: string | number];
  blur: [event: FocusEvent];
  focus: [event: FocusEvent];
}>();

const attrs = useAttrs();

const classes = computed(() =>
  cn(
    "flex h-9 w-full min-w-0 rounded-md border border-input bg-background px-3 py-1 text-sm shadow-xs transition-colors placeholder:text-muted-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background disabled:cursor-not-allowed disabled:opacity-50 file:border-0 file:bg-transparent file:text-sm file:font-medium file:text-foreground",
    props.class,
  ),
);

function onInput(e: Event) {
  const target = e.target as HTMLInputElement;
  let value: string | number = target.value;
  if (props.modelModifiers?.trim) value = value.trim();
  if (props.modelModifiers?.number) {
    const parsed = Number(value);
    // An unparsable entry keeps the typed text, exactly like Vue's own cast.
    value = value === "" || Number.isNaN(parsed) ? value : parsed;
  }
  emit("update:modelValue", value);
}
</script>

<template>
  <input
    v-bind="attrs"
    :type="type ?? 'text'"
    :value="modelValue"
    :placeholder="placeholder"
    :disabled="disabled"
    :required="required"
    :readonly="readonly"
    :autocomplete="autocomplete"
    :class="classes"
    @input="onInput"
    @blur="(e) => emit('blur', e)"
    @focus="(e) => emit('focus', e)"
  />
</template>