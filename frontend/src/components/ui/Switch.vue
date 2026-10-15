<script setup lang="ts">
import { type HTMLAttributes } from "vue";
import { SwitchRoot, SwitchThumb } from "reka-ui";
import { cn } from "@/lib/utils";

const props = defineProps<{
  modelValue?: boolean;
  disabled?: boolean;
  id?: string;
  // With a label the control renders inside it, so the text stays clickable
  // without a for/id pair at every call site.
  label?: string;
  class?: HTMLAttributes["class"];
  labelClass?: HTMLAttributes["class"];
}>();

const emit = defineEmits<{ "update:modelValue": [value: boolean] }>();

const track =
  "peer inline-flex h-5 w-9 shrink-0 items-center rounded-full border border-transparent bg-input transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50 data-[state=checked]:bg-primary";
const thumb =
  "pointer-events-none block h-4 w-4 translate-x-0.5 rounded-full bg-background shadow transition-transform data-[state=checked]:translate-x-[1.125rem]";
</script>

<template>
  <label v-if="label" :class="cn('flex cursor-pointer items-center gap-2 py-1 text-sm', labelClass)">
    <SwitchRoot
      :id="id"
      :model-value="modelValue ?? false"
      :disabled="disabled"
      :class="cn(track, props.class)"
      @update:model-value="(value) => emit('update:modelValue', value === true)"
    >
      <SwitchThumb :class="thumb" />
    </SwitchRoot>
    <span>{{ label }}</span>
  </label>
  <SwitchRoot
    v-else
    :id="id"
    :model-value="modelValue ?? false"
    :disabled="disabled"
    :class="cn(track, props.class)"
    @update:model-value="(value) => emit('update:modelValue', value === true)"
  >
    <SwitchThumb :class="thumb" />
  </SwitchRoot>
</template>
