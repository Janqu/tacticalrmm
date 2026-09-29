<template>
  <div>
    <CardContent v-if="supplies.length">
      <div class="text-caption text-grey-7 mb-2">Verbrauchsmaterial</div>
      <div v-for="item in supplies" :key="item.metric" class="mb-2">
        <div class="row items-center no-wrap">
          <div class="col-4">
            <div class="ellipsis text-body2">{{ item.label }}</div>
            <div v-if="item.daysLeft !== null" class="text-caption text-grey-7">
              reicht noch ~{{ item.daysLeft }} Tage
            </div>
          </div>
          <div class="col">
            <q-linear-progress
              rounded
              size="18px"
              :value="item.value / 100"
              :color="item.color"
              :track-color="$q.dark.isActive ? 'grey-9' : 'grey-3'"
            >
              <div class="absolute-full flex flex-center">
                <span class="text-caption text-white">{{ item.value }} %</span>
              </div>
            </q-linear-progress>
          </div>
        </div>
      </div>
    </CardContent>

    <Separator v-if="supplies.length && trays.length" />

    <CardContent v-if="trays.length">
      <div class="text-caption text-grey-7 mb-2">Papierschächte</div>
      <div v-for="item in trays" :key="item.metric" class="mb-2">
        <div class="row items-center no-wrap">
          <div class="col-4 ellipsis text-body2">{{ item.label }}</div>
          <div class="col">
            <q-linear-progress
              rounded
              size="18px"
              :value="item.value / 100"
              :color="item.color"
              :track-color="$q.dark.isActive ? 'grey-9' : 'grey-3'"
            >
              <div class="absolute-full flex flex-center">
                <span class="text-caption text-white">{{ item.value }} %</span>
              </div>
            </q-linear-progress>
          </div>
        </div>
      </div>
    </CardContent>

    <Separator v-if="counters.length" />

    <CardContent v-if="counters.length" class="row gap-4">
      <div v-for="item in counters" :key="item.metric" class="col-auto">
        <div class="text-h6">{{ item.value.toLocaleString("de-DE") }}</div>
        <div class="text-caption text-grey-7">{{ item.label }}</div>
      </div>
    </CardContent>

    <CardContent v-if="!supplies.length && !trays.length && !counters.length" class="text-grey-6">
      Keine Drucker-Messwerte. Läuft der Poller schon, und enthält die metric_map
      Einträge mit supply.* oder tray.*?
    </CardContent>
  </div>
</template>

<script setup>
import { computed } from "vue";
import {
  prettify,
  levelColor,
  supplyColor,
  forecastDays,
} from "@/components/qdt/supplyColors";
import Separator from "@/components/ui/Separator.vue";
import CardContent from "@/components/ui/CardContent.vue";

const props = defineProps({ readings: { type: Array, default: () => [] } });

/** newest sample per metric; readings arrive newest first from the API */
const latest = computed(() => {
  const seen = new Map();
  for (const reading of props.readings) {
    if (!seen.has(reading.metric) && reading.value !== null)
      seen.set(reading.metric, reading.value);
  }
  return seen;
});

function byPrefix(prefix, colorFn) {
  return [...latest.value.entries()]
    .filter(([metric]) => metric.startsWith(prefix))
    .sort((a, b) => a[0].localeCompare(b[0]))
    .map(([metric, value]) => ({
      metric,
      label: prettify(metric),
      value: Math.round(value * 10) / 10,
      color: colorFn(metric, value),
      daysLeft: forecastDays(props.readings, metric),
    }));
}

const supplies = computed(() => byPrefix("supply.", supplyColor));

const trays = computed(() => byPrefix("tray.", (_, value) => levelColor(value)));

const counters = computed(() =>
  [...latest.value.entries()]
    .filter(([metric]) => metric.startsWith("pages."))
    .map(([metric, value]) => ({ metric, label: prettify(metric), value })),
);
</script>
