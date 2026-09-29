<script setup lang="ts">
import type { HTMLAttributes } from "vue";
import { cn } from "@/lib/utils";
import { DropdownMenuLabel } from "reka-ui";

defineProps<{
  class?: HTMLAttributes["class"];
}>();
</script>

<template>
  <DropdownMenuLabel
    :class="
      cn('px-2 py-1.5 text-xs font-semibold text-muted-foreground', $attrs.class as string)
    "
  >
    <slot />
  </DropdownMenuLabel>
</template>