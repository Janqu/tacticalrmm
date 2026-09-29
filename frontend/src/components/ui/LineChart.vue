<script setup lang="ts">
import { computed, ref, type HTMLAttributes } from "vue";
import { cn } from "@/lib/utils";

interface Point {
  /** Timestamp in ms or any monotonic number */
  x: number;
  /** Value to plot */
  y: number;
}

interface Props {
  series: Point[];
  name?: string;
  height?: number;
  yMin?: number;
  yMax?: number;
  yLabel?: string;
  /** Show area fill below the line */
  filled?: boolean;
  class?: HTMLAttributes["class"];
}

const props = withDefaults(defineProps<Props>(), {
  name: "",
  height: 240,
  filled: true,
});

const PAD_LEFT = 44;
const PAD_RIGHT = 16;
const PAD_TOP = 16;
const PAD_BOTTOM = 28;

const width = 800;

const bounds = computed(() => {
  if (!props.series.length) {
    return { xMin: 0, xMax: 1, yMin: 0, yMax: 1 };
  }
  const xs = props.series.map((p) => p.x);
  const ys = props.series.map((p) => p.y);
  const xMin = props.yMin !== undefined ? props.yMin : Math.min(...ys);
  const xMax = props.yMax !== undefined ? props.yMax : Math.max(...ys);
  return {
    xMin: Math.min(...xs),
    xMax: Math.max(...xs),
    yMin: Math.min(xMin, 0),
    yMax: Math.max(xMax, 1),
  };
});

function scaleX(x: number) {
  const { xMin, xMax } = bounds.value;
  const span = xMax - xMin || 1;
  return PAD_LEFT + ((x - xMin) / span) * (width - PAD_LEFT - PAD_RIGHT);
}

function scaleY(y: number) {
  const { yMin, yMax } = bounds.value;
  const span = yMax - yMin || 1;
  return (
    PAD_TOP +
    (1 - (y - yMin) / span) * (props.height - PAD_TOP - PAD_BOTTOM)
  );
}

const path = computed(() => {
  if (!props.series.length) return "";
  return props.series
    .map((p, i) => `${i === 0 ? "M" : "L"} ${scaleX(p.x).toFixed(2)} ${scaleY(p.y).toFixed(2)}`)
    .join(" ");
});

const areaPath = computed(() => {
  if (!props.series.length) return "";
  const first = props.series[0];
  const last = props.series[props.series.length - 1];
  const baseY = scaleY(Math.min(bounds.value.yMin, 0));
  return [
    `M ${scaleX(first.x).toFixed(2)} ${baseY.toFixed(2)}`,
    ...props.series.map(
      (p) => `L ${scaleX(p.x).toFixed(2)} ${scaleY(p.y).toFixed(2)}`,
    ),
    `L ${scaleX(last.x).toFixed(2)} ${baseY.toFixed(2)}`,
    "Z",
  ].join(" ");
});

const yTicks = computed(() => {
  const { yMin, yMax } = bounds.value;
  const ticks: { y: number; label: string }[] = [];
  const steps = 4;
  for (let i = 0; i <= steps; i++) {
    const y = yMin + ((yMax - yMin) * i) / steps;
    ticks.push({ y, label: formatTick(y) });
  }
  return ticks;
});

const xTicks = computed(() => {
  if (!props.series.length) return [] as { x: number; label: string }[];
  const { xMin, xMax } = bounds.value;
  const steps = Math.min(6, props.series.length);
  const ticks: { x: number; label: string }[] = [];
  for (let i = 0; i <= steps; i++) {
    const x = xMin + ((xMax - xMin) * i) / steps;
    ticks.push({ x, label: formatTick(x) });
  }
  return ticks;
});

function formatTick(v: number) {
  if (Number.isFinite(v) && Math.abs(v) > 1e10) {
    const d = new Date(v);
    if (!Number.isNaN(d.getTime())) {
      const dd = String(d.getDate()).padStart(2, "0");
      const mm = String(d.getMonth() + 1).padStart(2, "0");
      const hh = String(d.getHours()).padStart(2, "0");
      const mi = String(d.getMinutes()).padStart(2, "0");
      return `${dd}.${mm}. ${hh}:${mi}`;
    }
  }
  if (Number.isInteger(v)) return String(v);
  if (Math.abs(v) >= 100) return v.toFixed(0);
  if (Math.abs(v) >= 10) return v.toFixed(1);
  return v.toFixed(2);
}

const hover = ref<{ index: number; x: number; y: number } | null>(null);

const hoverPoint = computed(() =>
  hover.value ? props.series[hover.value.index] : null,
);

function handleMove(evt: MouseEvent) {
  if (!props.series.length) return;
  const target = evt.currentTarget as SVGElement;
  const rect = target.getBoundingClientRect();
  const ratio = (evt.clientX - rect.left) / rect.width;
  const px = ratio * width;
  const { xMin, xMax } = bounds.value;
  const xVal = xMin + ((xMax - xMin) * (px - PAD_LEFT)) / (width - PAD_LEFT - PAD_RIGHT);
  let closest = 0;
  let bestDelta = Infinity;
  props.series.forEach((p, i) => {
    const d = Math.abs(p.x - xVal);
    if (d < bestDelta) {
      bestDelta = d;
      closest = i;
    }
  });
  const point = props.series[closest];
  hover.value = { index: closest, x: scaleX(point.x), y: scaleY(point.y) };
}

function handleLeave() {
  hover.value = null;
}
</script>

<template>
  <div :class="cn('relative w-full', props.class)">
    <svg
      :viewBox="`0 0 ${width} ${height}`"
      preserveAspectRatio="none"
      :style="{ width: '100%', height: `${height}px` }"
      role="img"
      :aria-label="`${name || 'Series'} line chart with ${series.length} points`"
      @mousemove="handleMove"
      @mouseleave="handleLeave"
    >
      <g class="text-muted-foreground/40">
        <line
          v-for="(t, i) in yTicks"
          :key="`y-${i}`"
          :x1="PAD_LEFT"
          :x2="width - PAD_RIGHT"
          :y1="scaleY(t.y)"
          :y2="scaleY(t.y)"
          stroke="currentColor"
          stroke-width="1"
          stroke-dasharray="2 4"
        />
      </g>
      <g class="font-mono text-[10px] fill-muted-foreground">
        <text
          v-for="(t, i) in yTicks"
          :key="`yl-${i}`"
          :x="PAD_LEFT - 6"
          :y="scaleY(t.y) + 3"
          text-anchor="end"
        >
          {{ t.label }}
        </text>
      </g>
      <g class="font-mono text-[10px] fill-muted-foreground">
        <text
          v-for="(t, i) in xTicks"
          :key="`xl-${i}`"
          :x="scaleX(t.x)"
          :y="height - 8"
          text-anchor="middle"
        >
          {{ t.label }}
        </text>
      </g>
      <path
        v-if="filled && areaPath"
        :d="areaPath"
        class="fill-brand/15"
      />
      <path
        v-if="path"
        :d="path"
        fill="none"
        class="stroke-brand"
        stroke-width="2"
        stroke-linejoin="round"
        stroke-linecap="round"
      />
      <g v-if="hoverPoint">
        <line
          :x1="hover!.x"
          :x2="hover!.x"
          :y1="PAD_TOP"
          :y2="height - PAD_BOTTOM"
          class="stroke-muted-foreground/50"
          stroke-width="1"
          stroke-dasharray="3 3"
        />
        <circle
          :cx="hover!.x"
          :cy="hover!.y"
          r="4"
          class="fill-brand"
        />
      </g>
    </svg>
    <div
      v-if="hoverPoint"
      class="pointer-events-none absolute z-10 rounded-md border border-border bg-popover px-2 py-1 text-xs shadow-md"
      :style="{
        left: `${(hover!.x / width) * 100}%`,
        top: '8px',
        transform: 'translateX(-50%)',
      }"
    >
      <div class="font-mono tabular-nums text-foreground">
        {{ formatTick(hoverPoint.y) }}
      </div>
      <div class="font-mono text-[10px] text-muted-foreground">
        {{ formatTick(hoverPoint.x) }}
      </div>
    </div>
    <div
      v-else-if="!series.length"
      class="absolute inset-0 flex items-center justify-center text-xs text-muted-foreground"
    >
      Keine Daten im Zeitraum
    </div>
  </div>
</template>
