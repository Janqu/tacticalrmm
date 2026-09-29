<template>
  <q-page class="qdt-agent-view">
    <SummaryTab />
    <Separator class="qdt-agent-divider" />
    <SubTableTabs
      :style="{ height: `${tabHeight + 38}px` }"
      :activeTabs="[
        'checks',
        'tasks',
        'patches',
        'software',
        'history',
        'notes',
        'assets',
        'backup',
        'audit',
      ]"
    />
  </q-page>
</template>

<script>
// composition imports
import { defineComponent, ref, watch } from "vue";
import { useRoute } from "vue-router";
import { useQuasar } from "quasar";

// ui imports
import SummaryTab from "@/components/agents/SummaryTab.vue";
import SubTableTabs from "@/components/SubTableTabs.vue";
import { useDashboardStore, useClientsStore } from "@/stores";
import Separator from "@/components/ui/Separator.vue";

export default defineComponent({
  name: "AgentView",
  components: {

    Separator,
    SummaryTab,
    SubTableTabs,
  },
  provide() {
    return {
      // eslint-disable-next-line @typescript-eslint/no-empty-function
      refreshDashboard: () => {}, // noop
    };
  },
  setup() {
    const route = useRoute();
    const $q = useQuasar();

    const tabHeight = ref($q.screen.height - 309 - 50 - 36);

    useClientsStore().setActiveRow(route.params.agent_id);
    useDashboardStore().tabHeight = `${tabHeight.value}px`;

    // watch for route change
    watch(
      () => route.params.agent_id,
      () => {
        useClientsStore().setActiveRow(route.params.agent_id);
      }
    );

    return {
      tabHeight,
    };
  },
});
</script>

<style scoped>
.qdt-agent-view {
  padding: 0.75rem;
  background: $qdt-surface-2-light;
}

body.body--dark .qdt-agent-view {
  background: $qdt-surface-2-dark;
}

.qdt-agent-divider {
  margin: 0.5rem 0;
}
</style>
