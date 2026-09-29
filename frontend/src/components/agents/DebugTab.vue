<template>
  <div v-if="!selectedAgent" class="p-2">No agent selected</div>
  <div v-else>
    <DebugLog :agent="selectedAgent" :tabHeight="tabHeight" />
  </div>
</template>

<script>
// composition imports
import { computed } from "vue";
// ui imports
import DebugLog from "@/components/logs/DebugLog.vue";
import { useClientsStore, useDashboardStore } from "@/stores";

export default {
  name: "DebugTab",
  components: {
    DebugLog,
  },
  setup() {
    const selectedAgent = computed(() => useClientsStore().selectedRow);
    const tabHeight = computed(() => useDashboardStore().tabHeight);

    return {
      // computed
      selectedAgent,
      tabHeight,
    };
  },
};
</script>
