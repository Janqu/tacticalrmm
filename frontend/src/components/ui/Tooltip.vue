<script setup lang="ts">
import {
  TooltipProvider,
  TooltipRoot,
  TooltipTrigger,
  TooltipPortal,
  TooltipContent,
  TooltipArrow,
} from "reka-ui";
import { cn } from "@/lib/utils";

interface Props {
  content?: string;
  side?: "top" | "right" | "bottom" | "left";
  align?: "start" | "center" | "end";
  delay?: number;
  open?: boolean;
  class?: string;
}

const props = withDefaults(defineProps<Props>(), {
  side: "top",
  align: "center",
  delay: 300,
});

const open = defineModel<boolean>("open", { default: false });
</script>

<template>
  <TooltipProvider>
  <TooltipRoot v-model:open="open" :delay-duration="delay">
    <TooltipTrigger as-child>
      <slot name="trigger"><slot /></slot>
    </TooltipTrigger>
    <TooltipPortal>
      <TooltipContent
        :side="side"
        :align="align"
        :side-offset="4"
        :class="
          cn(
            'z-50 overflow-hidden rounded-md bg-foreground px-2.5 py-1 text-xs text-background shadow-md',
            'data-[state=delayed-open]:animate-in data-[state=closed]:animate-out data-[state=closed]:fade-out-0 data-[state=delayed-open]:fade-in-0 data-[state=closed]:zoom-out-95 data-[state=delayed-open]:zoom-in-95',
            props.class,
          )
        "
      >
        <slot v-if="$slots.trigger">{{ content }}</slot>
        <template v-else>{{ content }}</template>
        <TooltipArrow class="fill-foreground" :width="8" :height="4" />
      </TooltipContent>
    </TooltipPortal>
  </TooltipRoot>
  </TooltipProvider>
</template>
