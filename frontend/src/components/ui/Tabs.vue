<script setup lang="ts">
import { TabsRoot, TabsList } from "reka-ui";
import { type HTMLAttributes } from "vue";
import { cn } from "@/lib/utils";

interface Props {
  modelValue?: string;
  defaultValue?: string;
  class?: HTMLAttributes["class"];
  listClass?: HTMLAttributes["class"];
}

defineProps<Props>();

const emit = defineEmits<{
  "update:modelValue": [value: string];
}>();
</script>

<template>
  <TabsRoot
    :model-value="modelValue"
    :default-value="defaultValue"
    @update:model-value="(v) => emit('update:modelValue', v ?? '')"
  >
    <TabsList
      :class="
          cn(
            'inline-flex h-9 items-center justify-start gap-1 rounded-lg bg-muted p-1 text-muted-foreground',
            listClass,
          )
        "
    >
      <slot name="list" />
    </TabsList>
    <slot />
  </TabsRoot>
</template>