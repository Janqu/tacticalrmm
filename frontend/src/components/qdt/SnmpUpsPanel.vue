<template>
  <CardContent v-if="charge !== null">
    <div class="text-caption text-grey-7 mb-2">Batterie</div>
    <q-linear-progress
      rounded
      size="18px"
      :value="charge / 100"
      :color="levelColor(charge)"
      :track-color="$q.dark.isActive ? 'grey-9' : 'grey-3'"
    >
      <div class="absolute-full flex flex-center">
        <span class="text-caption text-white">{{ charge }} %</span>
      </div>
    </q-linear-progress>

    <div class="row gap-4 mt-2">
      <div v-if="minutes !== null" class="col-auto">
        <div class="text-h6">{{ minutes }} min</div>
        <div class="text-caption text-grey-7">Restlaufzeit</div>
      </div>
      <div v-if="load !== null" class="col-auto">
        <div class="text-h6">{{ load }} %</div>
        <div class="text-caption text-grey-7">Last</div>
      </div>
      <div v-if="statusLabel" class="col-auto">
        <div class="text-h6">{{ statusLabel }}</div>
        <div class="text-caption text-grey-7">Batteriestatus</div>
      </div>
    </div>
  </CardContent>

  <CardContent v-else  class="text-grey-6">
    Keine USV-Messwerte. Läuft der Poller schon?
  </CardContent>
</template>

<script setup>
import { computed } from "vue";
import { levelColor } from "@/components/qdt/supplyColors";
import CardContent from "@/components/ui/CardContent.vue";

const props = defineProps({ readings: { type: Array, default: () => [] } });

// UPS-MIB upsBatteryStatus
const BATTERY_STATUS = {
  1: "unbekannt",
  2: "normal",
  3: "niedrig",
  4: "leer",
};

const latest = computed(() => {
  const seen = new Map();
  for (const reading of props.readings) {
    if (!seen.has(reading.metric) && reading.value !== null)
      seen.set(reading.metric, reading.value);
  }
  return seen;
});

function rounded(metric) {
  const value = latest.value.get(metric);
  return value === undefined ? null : Math.round(value * 10) / 10;
}

const charge = computed(() => rounded("battery.charge_percent"));
const minutes = computed(() => rounded("battery.minutes_remaining"));
const load = computed(() => rounded("output.load_percent"));
const statusLabel = computed(() => {
  const value = latest.value.get("battery.status");
  return value === undefined ? null : BATTERY_STATUS[value] ?? `Code ${value}`;
});
</script>
