<template>
  <Card v-if="sample" class="border-border">
    <CardContent class="space-y-3">
      <div>
        <h3 class="text-base font-semibold tracking-tight">
          Zebra · Druckerzustand
        </h3>
      </div>

      <Badge :variant="statusVariant" class="gap-1.5 px-2.5 py-1 text-sm">
        <component :is="statusIcon" class="h-3.5 w-3.5" />
        {{ status.label }}
      </Badge>

      <p class="text-sm">{{ status.detail }}</p>
      <p class="font-mono text-xs text-muted-foreground">
        Stand: {{ new Date(sample.timestamp).toLocaleString("de-DE") }}
      </p>
    </CardContent>
  </Card>
</template>

<script setup lang="ts">
import { computed, ref, onMounted, onBeforeUnmount, type Component } from "vue";
import {
  CheckCircle2,
  AlertTriangle,
  AlertOctagon,
  HelpCircle,
  Clock,
} from "lucide-vue-next";
import { zebraStatusLabel } from "./zebraStatus";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import Badge from "@/components/ui/Badge.vue";

interface Reading {
  metric: string;
  value: unknown;
  timestamp: string;
}

const props = defineProps<{ readings?: Reading[] }>();

const COLOR_TO_VARIANT: Record<string, "success" | "warning" | "destructive" | "outline"> = {
  positive: "success",
  warning: "warning",
  negative: "destructive",
  grey: "outline",
};

const COLOR_TO_ICON: Record<string, Component> = {
  positive: CheckCircle2,
  warning: AlertTriangle,
  negative: AlertOctagon,
  grey: Clock,
};

const sample = computed(() =>
  (props.readings ?? [])
    .filter((r) => r.metric === "printer.state")
    .reduce<Reading | null>(
      (latest, row) =>
        !latest || Date.parse(row.timestamp) > Date.parse(latest.timestamp)
          ? row
          : latest,
      null,
    ),
);

const now = ref(Date.now());
let timer: ReturnType<typeof setInterval> | undefined;

onMounted(() => {
  timer = setInterval(() => {
    now.value = Date.now();
  }, 30000);
});

onBeforeUnmount(() => {
  if (timer) clearInterval(timer);
});

const status = computed(() =>
  zebraStatusLabel(sample.value, props.readings ?? [], now.value),
);

const statusVariant = computed(
  () => COLOR_TO_VARIANT[status.value.color] ?? "outline",
);
const statusIcon = computed<Component>(
  () => COLOR_TO_ICON[status.value.color] ?? HelpCircle,
);
</script>