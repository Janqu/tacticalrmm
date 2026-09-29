<template>
  <q-layout container view="hHh lpr lfr">
    <q-header
      :class="{ 'bg-dark': $q.dark.isActive, 'bg-light': !$q.dark.isActive, 'qdt-subtabs-header': true, }"
    >
      <q-tabs
        v-model="subtab"
        dense
        inline-label
        class="qdt-subtabs-tabs text-grey"
        active-color="primary"
        indicator-color="primary"
        align="left"
        narrow-indicator
        no-caps
      >
        <q-tab
          v-if="activeTabs.includes('summary')"
          content-class="min-width"
          name="summary"
          icon="fas fa-info-circle"
          size="xs"
          label="Summary"
        />
        <q-tab
          v-if="activeTabs.includes('checks')"
          content-class="min-width"
          name="checks"
          icon="fas fa-check-double"
          label="Checks"
        />
        <q-tab
          v-if="activeTabs.includes('tasks')"
          content-class="min-width"
          name="tasks"
          icon="fas fa-tasks"
          label="Tasks"
        />
        <q-tab
          v-if="activeTabs.includes('patches')"
          content-class="min-width"
          name="patches"
          icon="system_update"
          label="Patches"
        />
        <q-tab
          v-if="activeTabs.includes('software')"
          content-class="min-width"
          name="software"
          icon="fab fa-windows"
          label="Software"
        />
        <q-tab
          v-if="activeTabs.includes('history')"
          content-class="min-width"
          name="history"
          icon="history"
          label="History"
        />
        <q-tab
          v-if="activeTabs.includes('notes')"
          content-class="min-width"
          name="notes"
          icon="far fa-sticky-note"
          label="Notes"
        />
        <q-tab
          v-if="activeTabs.includes('assets')"
          content-class="min-width"
          name="assets"
          icon="fas fa-barcode"
          label="Assets"
        />
        <q-tab
          v-if="activeTabs.includes('backup')"
          content-class="min-width"
          name="backup"
          icon="backup"
          label="Backup"
        />
        <q-tab
          v-if="activeTabs.includes('debug')"
          content-class="min-width"
          name="debug"
          icon="bug_report"
          label="Debug"
        />
        <q-tab
          v-if="activeTabs.includes('audit')"
          content-class="min-width"
          name="audit"
          icon="travel_explore"
          label="Audit"
        />
      </q-tabs>
      <Separator />
    </q-header>
    <q-page-container class="qdt-subtabs-container">
      <q-tab-panels v-model="subtab" :animated="false" class="qdt-subtabs-panels">
        <q-tab-panel
          v-if="activeTabs.includes('summary')"
          name="summary"
          class="p-0"
        >
          <SummaryTab />
        </q-tab-panel>
        <q-tab-panel
          v-if="activeTabs.includes('checks')"
          name="checks"
          class="p-0"
        >
          <ChecksTab />
        </q-tab-panel>
        <q-tab-panel
          v-if="activeTabs.includes('tasks')"
          name="tasks"
          class="p-0"
        >
          <AutomatedTasksTab />
        </q-tab-panel>
        <q-tab-panel
          v-if="activeTabs.includes('patches')"
          name="patches"
          class="p-0"
        >
          <WinUpdateTab />
        </q-tab-panel>
        <q-tab-panel
          v-if="activeTabs.includes('software')"
          name="software"
          class="p-0"
        >
          <SoftwareTab />
        </q-tab-panel>
        <q-tab-panel
          v-if="activeTabs.includes('history')"
          name="history"
          class="p-0"
        >
          <HistoryTab />
        </q-tab-panel>
        <q-tab-panel
          v-if="activeTabs.includes('notes')"
          name="notes"
          class="p-0"
        >
          <NotesTab />
        </q-tab-panel>
        <q-tab-panel
          v-if="activeTabs.includes('assets')"
          name="assets"
          class="p-0"
        >
          <AssetsTab />
        </q-tab-panel>
        <q-tab-panel
          v-if="activeTabs.includes('backup')"
          name="backup"
          class="p-0"
        >
          <BackupTab />
        </q-tab-panel>
        <q-tab-panel
          v-if="activeTabs.includes('debug')"
          name="debug"
          class="p-0"
        >
          <DebugTab />
        </q-tab-panel>
        <q-tab-panel
          v-if="activeTabs.includes('audit')"
          name="audit"
          class="p-0"
        >
          <AuditTab />
        </q-tab-panel>
      </q-tab-panels>
    </q-page-container>
  </q-layout>
</template>

<script>
// composition imports
import { ref } from "vue";

// ui imports
import SummaryTab from "@/components/agents/SummaryTab.vue";
import ChecksTab from "@/components/agents/ChecksTab.vue";
import AutomatedTasksTab from "@/components/agents/AutomatedTasksTab.vue";
import WinUpdateTab from "@/components/agents/WinUpdateTab.vue";
import SoftwareTab from "@/components/agents/SoftwareTab.vue";
import HistoryTab from "@/components/agents/HistoryTab.vue";
import AuditTab from "@/components/agents/AuditTab.vue";
import DebugTab from "@/components/agents/DebugTab.vue";
import AssetsTab from "@/components/agents/AssetsTab.vue";
import BackupTab from "@/components/agents/BackupTab.vue";
import NotesTab from "@/components/agents/NotesTab.vue";
import Separator from "@/components/ui/Separator.vue";

export default {
  name: "SubTableTabs",
  components: {

    Separator,
    SummaryTab,
    ChecksTab,
    AutomatedTasksTab,
    WinUpdateTab,
    SoftwareTab,
    HistoryTab,
    AuditTab,
    DebugTab,
    AssetsTab,
    BackupTab,
    NotesTab,
  },
  props: {
    activeTabs: {
      type: Array,
      default: () => [
        "summary",
        "checks",
        "tasks",
        "patches",
        "software",
        "history",
        "notes",
        "assets",
        "debug",
        "audit",
      ],
    },
  },
  setup(props) {
    return {
      subtab: ref(props.activeTabs[0]),
    };
  },
};
</script>

<style scoped>
.qdt-subtabs-header {
  border-bottom: 1px solid $qdt-border-light;
}

body.body--dark .qdt-subtabs-header {
  border-color: $qdt-border-dark;
}

.qdt-subtabs-tabs :deep(.q-tab) {
  border-radius: 8px 8px 0 0;
  min-height: 40px;
  padding: 0 0.875rem;
}

.qdt-subtabs-tabs :deep(.q-tab--active) {
  background: rgba($qdt-magenta, 0.06);
}

body.body--dark .qdt-subtabs-tabs :deep(.q-tab--active) {
  background: rgba($qdt-peach, 0.1);
}

.qdt-subtabs-container {
  background: transparent;
}

.qdt-subtabs-panels {
  background: transparent;
}
</style>
