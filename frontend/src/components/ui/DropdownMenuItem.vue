<script setup lang="ts">
import { computed, type HTMLAttributes } from "vue";
import { cn } from "@/lib/utils";
import { DropdownMenuItem } from "reka-ui";

const props = defineProps<{
  disabled?: boolean;
  class?: HTMLAttributes["class"];
}>();

const classes = computed(() =>
  cn(
    "relative flex cursor-default select-none items-center gap-2 rounded-sm px-2 py-1.5 text-sm outline-none transition-colors focus:bg-accent focus:text-accent-foreground data-[disabled]:pointer-events-none data-[disabled]:opacity-50",
    props.class,
  ),
);
</script>

<template>
  <DropdownMenuItem :disabled="disabled" :class="classes">
    <slot />
  </DropdownMenuItem>
</template>