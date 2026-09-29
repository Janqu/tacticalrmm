<script setup lang="ts">
import { computed, type HTMLAttributes } from "vue";
import { cn } from "@/lib/utils";

interface BarItem {
  label: string;
  value: number;
  color?: string;
}

interface Props {
  data: BarItem[];
  showValues?: boolean;
  class?: HTMLAttributes["class"];
}

const props = withDefaults(defineProps<Props>(), { showValues: true });

const max = computed(() =>
  Math.max(1, ...props.data.map((d) => Math.max(0, d.value))),
);
</script>

<template>
  <div :class="cn('flex flex-col gap-2', props.class)">
    <div v-for="item in data" :key="item.label" class="space-y-1">
      <div class="flex items-baseline justify-between text-xs">
        <span class="font-medium text-muted-foreground">{{ item.label }}</span>
        <span
          v-if="showValues"
          class="font-mono tabular-nums text-foreground"
        >
          {{ item.value }}
        </span>
      </div>
      <div class="h-2 w-full overflow-hidden rounded-full bg-secondary">
        <div
          :class="cn(
            'h-full rounded-full transition-all duration-300',
            item.color || 'bg-brand',
          )"
          :style="{ width: `${(Math.max(0, item.value) / max) * 100}%` }"
        />
      </div>
    </div>
  </div>
</template>
