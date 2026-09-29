<script setup lang="ts">
import { computed, type HTMLAttributes } from "vue";
import { cn } from "@/lib/utils";

interface Segment {
  value: number;
  color: string;
  label?: string;
}

interface Props {
  data: Segment[];
  size?: number;
  thickness?: number;
  trackClass?: string;
  showLabels?: boolean;
  class?: HTMLAttributes["class"];
}

const props = withDefaults(defineProps<Props>(), {
  size: 96,
  thickness: 10,
  trackClass: "stroke-secondary",
  showLabels: false,
});

const total = computed(() =>
  Math.max(1, props.data.reduce((acc, s) => acc + Math.max(0, s.value), 0)),
);

const radius = computed(() => (props.size - props.thickness) / 2);
const circumference = computed(() => 2 * Math.PI * radius.value);
const center = computed(() => props.size / 2);

const segments = computed(() => {
  let offset = 0;
  return props.data.map((segment) => {
    const fraction = Math.max(0, segment.value) / total.value;
    const length = fraction * circumference.value;
    const dashArray = `${length} ${circumference.value - length}`;
    const dashOffset = -offset;
    offset += length;
    return {
      ...segment,
      dashArray,
      dashOffset,
      fraction,
    };
  });
});
</script>

<template>
  <div :class="cn('flex items-center gap-4', props.class)">
    <div class="relative" :style="{ width: `${size}px`, height: `${size}px` }">
      <svg
        :width="size"
        :height="size"
        :viewBox="`0 0 ${size} ${size}`"
        class="-rotate-90"
        role="img"
        :aria-label="`Donut chart, ${data.length} segments`"
      >
        <circle
          :cx="center"
          :cy="center"
          :r="radius"
          fill="none"
          :stroke-width="thickness"
          :class="trackClass"
        />
        <circle
          v-for="(seg, i) in segments"
          :key="i"
          :cx="center"
          :cy="center"
          :r="radius"
          fill="none"
          :stroke="seg.color"
          :stroke-width="thickness"
          :stroke-dasharray="seg.dashArray"
          :stroke-dashoffset="seg.dashOffset"
          stroke-linecap="butt"
        />
      </svg>
      <div
        class="absolute inset-0 flex flex-col items-center justify-center text-center"
      >
        <slot />
      </div>
    </div>
    <ul v-if="showLabels" class="space-y-1 text-xs">
      <li
        v-for="(seg, i) in segments"
        :key="i"
        class="flex items-center gap-2"
      >
        <span
          class="inline-block h-2 w-2 rounded-full"
          :style="{ backgroundColor: seg.color }"
        />
        <span class="text-muted-foreground">{{ seg.label ?? `Segment ${i + 1}` }}</span>
        <span class="font-mono tabular-nums text-foreground">
          {{ Math.round(seg.fraction * 100) }}%
        </span>
      </li>
    </ul>
  </div>
</template>
