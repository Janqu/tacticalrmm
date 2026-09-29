<template>
  <CardContent v-if="entries.length" class="row gap-4">
    <div v-for="item in entries" :key="item.metric" class="col-auto">
      <div class="text-h6">{{ item.display }}</div>
      <div class="text-caption text-grey-7">{{ item.label }}</div>
    </div>
  </CardContent>

  <CardContent v-else  class="text-grey-6">
    Noch keine Messwerte. Der Probe-Agent muss das Gerät erst abfragen.
  </CardContent>
</template>

<script setup>
import { computed } from "vue";
import { prettify } from "@/components/qdt/supplyColors";
import CardContent from "@/components/ui/CardContent.vue";

const props = defineProps({ readings: { type: Array, default: () => [] } });

/** newest sample per metric as a plain key-value list; there is no type-specific
 * layout for switches, firewalls and the rest, but the numbers still beat none */
const entries = computed(() => {
  const seen = new Map();
  for (const reading of props.readings) {
    if (!seen.has(reading.metric) && reading.value !== null)
      seen.set(reading.metric, reading.value);
  }
  return [...seen.entries()].map(([metric, value]) => ({
    metric,
    label: prettify(metric),
    display: Number.isInteger(value)
      ? value.toLocaleString("de-DE")
      : Math.round(value * 100) / 100,
  }));
});
</script>
