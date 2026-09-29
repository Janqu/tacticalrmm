<script setup lang="ts">
import { computed, type HTMLAttributes } from "vue";
import { cn } from "@/lib/utils";

interface Props {
  modelValue?: number;
  max?: number;
  variant?: "default" | "success" | "warning" | "destructive" | "brand";
  size?: "sm" | "md" | "lg";
  showValue?: boolean;
  circular?: boolean;
  class?: HTMLAttributes["class"];
}

const props = withDefaults(defineProps<Props>(), {
  modelValue: 0,
  max: 100,
  variant: "default",
  size: "md",
  showValue: false,
  circular: false,
});

const percent = computed(() => {
  const v = (props.modelValue / props.max) * 100;
  return Math.max(0, Math.min(100, v));
});

const barClass = computed(() => {
  switch (props.variant) {
    case "success":
      return "bg-emerald-500";
    case "warning":
      return "bg-amber-500";
    case "destructive":
      return "bg-red-500";
    case "brand":
      return "bg-brand";
    default:
      return "bg-primary";
  }
});

const sizeClass = computed(() => {
  switch (props.size) {
    case "sm":
      return "h-1.5";
    case "lg":
      return "h-3";
    default:
      return "h-2";
  }
});

const circularSize = computed(() => {
  switch (props.size) {
    case "sm":
      return 32;
    case "lg":
      return 64;
    default:
      return 48;
  }
});

const circularStroke = computed(() => {
  switch (props.size) {
    case "sm":
      return 4;
    case "lg":
      return 8;
    default:
      return 6;
  }
});

const circularRadius = computed(
  () => (circularSize.value - circularStroke.value) / 2,
);
const circularCircumference = computed(() => 2 * Math.PI * circularRadius.value);
const circularDashOffset = computed(
  () => circularCircumference.value * (1 - percent.value / 100),
);

const circularStrokeClass = computed(() => {
  switch (props.variant) {
    case "success":
      return "stroke-emerald-500";
    case "warning":
      return "stroke-amber-500";
    case "destructive":
      return "stroke-red-500";
    case "brand":
      return "stroke-brand";
    default:
      return "stroke-primary";
  }
});
</script>

<template>
  <div v-if="circular" :class="cn('relative inline-flex items-center justify-center', props.class)">
    <svg
      :width="circularSize"
      :height="circularSize"
      :viewBox="`0 0 ${circularSize} ${circularSize}`"
      class="-rotate-90"
      role="img"
      :aria-label="`Progress ${Math.round(percent)}%`"
    >
      <circle
        :cx="circularSize / 2"
        :cy="circularSize / 2"
        :r="circularRadius"
        fill="none"
        stroke-width="circularStroke"
        class="stroke-secondary"
      />
      <circle
        :cx="circularSize / 2"
        :cy="circularSize / 2"
        :r="circularRadius"
        fill="none"
        :stroke-width="circularStroke"
        :stroke-dasharray="circularCircumference"
        :stroke-dashoffset="circularDashOffset"
        stroke-linecap="round"
        :class="circularStrokeClass"
      />
    </svg>
    <span
      v-if="showValue"
      class="absolute font-mono text-[10px] tabular-nums text-muted-foreground"
    >
      {{ Math.round(percent) }}%
    </span>
  </div>
  <div v-else :class="cn('flex items-center gap-2', props.class)">
    <div
      :class="cn('w-full overflow-hidden rounded-full bg-secondary', sizeClass)"
    >
      <div
        :class="cn('h-full transition-all duration-300', barClass)"
        :style="{ width: `${percent}%` }"
      />
    </div>
    <span
      v-if="showValue"
      class="min-w-[3ch] text-right font-mono text-xs tabular-nums text-muted-foreground"
    >
      {{ Math.round(percent) }}%
    </span>
  </div>
</template>
