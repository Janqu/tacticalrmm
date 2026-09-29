<template>
  <div v-if="!selectedAgent" class="p-2">No agent selected</div>
  <div v-else>
    <AuditManager :agent="selectedAgent" :tabHeight="tabHeight" />
  </div>
</template>

<script>
// composition imports
import { computed } from "vue";
// ui imports
import AuditManager from "@/components/logs/AuditManager.vue";
import { useClientsStore, useDashboardStore } from "@/stores";

export default {
  name: "AuditTab",
  components: {
    AuditManager,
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
