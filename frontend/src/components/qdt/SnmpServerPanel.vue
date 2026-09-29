<template>
  <Card v-if="entries.length" class="border-border">
    <CardContent class="space-y-3">
      <div>
        <p class="text-xs font-medium uppercase tracking-wider text-muted-foreground">
          Systemzustand (iLO / iDRAC / BMC)
        </p>
      </div>

      <div class="flex flex-wrap gap-2">
        <div
          v-for="entry in entries"
          :key="entry.metric"
          :class="[
            'flex items-center gap-2 rounded-md border px-3 py-1.5 text-sm font-medium',
            entry.classes,
          ]"
        >
          <component :is="entry.iconComponent" class="h-3.5 w-3.5" />
          <span>{{ entry.label }}:</span>
          <span>{{ entry.text }}</span>
        </div>
      </div>
    </CardContent>
  </Card>

  <Card v-else class="border-dashed">
    <CardContent class="flex items-center gap-3 py-8 text-sm text-muted-foreground">
      <Server class="h-4 w-4" />
      Keine Systemzustand-Messwerte. Läuft der Poller schon?
    </CardContent>
  </Card>
</template>

<script setup lang="ts">
import { computed, type Component } from "vue";
import { HelpCircle, CheckCircle2, AlertTriangle, AlertOctagon, Server } from "lucide-vue-next";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";

interface Reading {
  metric: string;
  value: number | null;
}

const props = defineProps<{ readings?: Reading[] }>();

// Two different vendor enums share this panel, each keyed by its metric prefix.
interface Condition {
  text: string;
  bgClass: string;
  fgClass: string;
  iconComponent: Component;
}

const FAMILIES = [
  {
    prefix: "health.",
    // CPQHLTH-MIB Condition (HPE iLO): other(1) ok(2) degraded(3) failed(4)
    condition: {
      1: cond("unbekannt", "muted"),
      2: cond("ok", "success"),
      3: cond("eingeschränkt", "warning"),
      4: cond("ausgefallen", "destructive"),
    } as Record<number, Condition>,
    labels: {
      "health.overall": "Gesamt",
      "health.thermal": "Temperatur",
      "health.fan": "Lüfter",
      "health.power_supply": "Netzteil",
    },
  },
  {
    prefix: "idrac.",
    // Dell ObjectStatusEnum (iDRAC): other(1) unknown(2) ok(3) nonCritical(4)
    // critical(5) nonRecoverable(6)
    condition: {
      1: cond("unbekannt", "muted"),
      2: cond("unbekannt", "muted"),
      3: cond("ok", "success"),
      4: cond("eingeschränkt", "warning"),
      5: cond("kritisch", "destructive"),
      6: cond("nicht behebbar", "destructive"),
    } as Record<number, Condition>,
    labels: {
      "idrac.overall": "Gesamt",
      "idrac.storage": "Storage",
    },
  },
];

function cond(text: string, tone: "muted" | "success" | "warning" | "destructive"): Condition {
  const palette = {
    muted: {
      text,
      bgClass: "bg-muted",
      fgClass: "text-muted-foreground",
      iconComponent: HelpCircle,
    },
    success: {
      text,
      bgClass: "bg-emerald-500/15 border-emerald-500/30",
      fgClass: "text-emerald-700 dark:text-emerald-400",
      iconComponent: CheckCircle2,
    },
    warning: {
      text,
      bgClass: "bg-amber-500/15 border-amber-500/30",
      fgClass: "text-amber-700 dark:text-amber-400",
      iconComponent: AlertTriangle,
    },
    destructive: {
      text,
      bgClass: "bg-red-500/15 border-red-500/30",
      fgClass: "text-red-700 dark:text-red-400",
      iconComponent: AlertOctagon,
    },
  } as const;
  return palette[tone];
}

const latest = computed(() => {
  const seen = new Map<string, number>();
  for (const reading of props.readings ?? []) {
    if (!seen.has(reading.metric) && reading.value !== null)
      seen.set(reading.metric, reading.value);
  }
  return seen;
});

const entries = computed(() =>
  FAMILIES.flatMap((family) =>
    Object.entries(family.labels)
      .filter(([metric]) => latest.value.has(metric))
      .map(([metric, label]) => {
        const value = Math.round(latest.value.get(metric)!);
        const known = family.condition[value];
        return {
          metric,
          label,
          text: known ? known.text : `Code ${value}`,
          classes: known ? `${known.bgClass} ${known.fgClass}` : "bg-muted text-muted-foreground",
          iconComponent: known ? known.iconComponent : HelpCircle,
        };
      }),
  ),
);
</script>