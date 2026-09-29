<script setup lang="ts">
import { computed, type HTMLAttributes } from "vue";
import { cn } from "@/lib/utils";

const props = defineProps<{
  src?: string;
  alt?: string;
  fallback?: string;
  size?: "sm" | "md" | "lg";
  class?: HTMLAttributes["class"];
}>();

const sizeClass = computed(() => {
  switch (props.size) {
    case "sm":
      return "h-7 w-7 text-xs";
    case "lg":
      return "h-10 w-10 text-sm";
    default:
      return "h-8 w-8 text-xs";
  }
});

const initials = computed(() => {
  if (props.fallback) return props.fallback;
  if (!props.alt) return "?";
  return props.alt
    .split(/\s+/)
    .map((p) => p[0])
    .slice(0, 2)
    .join("")
    .toUpperCase();
});
</script>

<template>
  <div
    :class="
      cn(
        'relative inline-flex shrink-0 select-none items-center justify-center overflow-hidden rounded-full bg-secondary font-medium text-secondary-foreground ring-1 ring-border',
        sizeClass,
        props.class,
      )
    "
  >
    <img
      v-if="src"
      :src="src"
      :alt="alt"
      class="aspect-square h-full w-full object-cover"
    />
    <span v-else>{{ initials }}</span>
  </div>
</template>