<script setup lang="ts">
import { type HTMLAttributes } from "vue";
import { CheckboxIndicator, CheckboxRoot } from "reka-ui";
import { Check } from "lucide-vue-next";
import { cn } from "@/lib/utils";

const props = defineProps<{
  modelValue?: boolean;
  disabled?: boolean;
  id?: string;
  // With a label the control renders inside it, so the text stays clickable and
  // announced without a separate for/id pair at every call site.
  label?: string;
  class?: HTMLAttributes["class"];
  labelClass?: HTMLAttributes["class"];
}>();

const emit = defineEmits<{ "update:modelValue": [value: boolean] }>();
</script>

<template>
  <label
    v-if="label"
    :class="cn('flex cursor-pointer items-center gap-2 py-1 text-sm', labelClass)"
  >
    <CheckboxRoot
      :id="id"
      :model-value="modelValue ?? false"
      :disabled="disabled"
      :class="
        cn(
          'peer flex h-4 w-4 shrink-0 items-center justify-center rounded-sm border border-input text-primary-foreground shadow-xs transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50 data-[state=checked]:border-primary data-[state=checked]:bg-primary',
          props.class,
        )
      "
      @update:model-value="(value) => emit('update:modelValue', value === true)"
    >
      <CheckboxIndicator>
        <Check class="h-3.5 w-3.5" />
      </CheckboxIndicator>
    </CheckboxRoot>
    <span>{{ label }}</span>
  </label>
  <CheckboxRoot
    v-else
    :id="id"
    :model-value="modelValue ?? false"
    :disabled="disabled"
    :class="
      cn(
        'peer flex h-4 w-4 shrink-0 items-center justify-center rounded-sm border border-input text-primary-foreground shadow-xs transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50 data-[state=checked]:border-primary data-[state=checked]:bg-primary',
        props.class,
      )
    "
    @update:model-value="(value) => emit('update:modelValue', value === true)"
  >
    <CheckboxIndicator>
      <Check class="h-3.5 w-3.5" />
    </CheckboxIndicator>
  </CheckboxRoot>
</template>
