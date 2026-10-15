<template>
  <div v-if="!selectedAgent" class="p-2">No agent selected</div>
  <div v-else-if="agentPlatform.toLowerCase() !== 'windows'" class="p-2">
    Only supported for Windows agents at this time
  </div>
  <div v-else>
    <DataTable
      dense
      :rows="updates"
      :columns="columns"
      :filter="filter ?? ''"
      row-key="id"
      selection="multiple"
        :selectable-row="(row) => !row.installed"
      v-model:selected="selected"
      :loading="loading"
      :page-size="0"
      :page-size-options="[0, 50, 100]"
      sort-by="installed"
      empty-message="No Windows Updates"
    >
      <template #top>
        <div class="flex items-center gap-2 pb-2 flex-wrap">
          <UiButton variant="ghost" size="icon" aria-label="refresh" @click="getUpdates"><RefreshCw class="h-4 w-4" /></UiButton>
          <UiButton variant="ghost" @click="updateScan">Run Update Scan</UiButton>
          <UiButton variant="ghost" @click="installUpdates">Install Approved Updates</UiButton>
          <Separator orientation="vertical" inset class="mx-2" v-if="selectableCount > 0" />
          <q-btn
            v-if="selectableCount > 0"
            :label="`Approve Selected (${selectableCount})`"
            dense
            flat
            push
            no-caps
            color="primary"
            @click="bulkEditWinUpdates('approve')"
            class="mr-2"
          />
          <q-btn-dropdown
            v-if="selectableCount > 0"
            dense
            flat
            no-caps
            label="More"
            class="mr-2"
          >
            <q-list dense>
              <q-item clickable v-close-popup @click="bulkEditWinUpdates('ignore')">
                <q-item-section>Ignore</q-item-section>
              </q-item>
              <q-item clickable v-close-popup @click="bulkEditWinUpdates('inherit')">
                <q-item-section>Inherit</q-item-section>
              </q-item>
              <q-item clickable v-close-popup @click="bulkEditWinUpdates('nothing')">
                <q-item-section>Do Nothing</q-item-section>
              </q-item>
            </q-list>
          </q-btn-dropdown>

          <div class="flex-1 min-w-0" />

          <Search class="h-4 w-4 text-primary" />
          <Input v-model="filter" class="w-64" placeholder="Search" aria-label="Search" />
          <export-table-btn :data="updates" :columns="columns" />
        </div>
      </template>

      <template #row-menu="{ row }">
        <q-menu context-menu>
          <q-list dense style="min-width: 100px">
            <q-item
              v-if="!row.installed"
              clickable
              v-close-popup
              @click="editWinUpdate(row.id, 'inherit')"
            >
              <q-item-section>Inherit</q-item-section>
            </q-item>
            <q-item
              v-if="!row.installed"
              clickable
              v-close-popup
              @click="editWinUpdate(row.id, 'approve')"
            >
              <q-item-section>Approve</q-item-section>
            </q-item>
            <q-item
              v-if="!row.installed"
              clickable
              v-close-popup
              @click="editWinUpdate(row.id, 'ignore')"
            >
              <q-item-section>Ignore</q-item-section>
            </q-item>
            <q-item
              v-if="!row.installed"
              clickable
              v-close-popup
              @click="editWinUpdate(row.id, 'nothing')"
            >
              <q-item-section>Do Nothing</q-item-section>
            </q-item>
          </q-list>
        </q-menu>
      </template>

      <template #cell-action="{ row }">
        <Circle v-if="row.action === 'nothing'" />
        <Check class="text-primary" v-else-if="row.action === 'approve'" />
        <Check v-else-if="row.action === 'ignore'" />
        <Circle v-else-if="row.action === 'inherit'" />
      </template>

      <template #cell-installed="{ row }">
        <Check v-if="row.installed" />
        <ListChecks class="text-primary" v-else-if="row.action == 'approve'" />
        <Ban v-else-if="row.action == 'ignore'" />
        <AlertTriangle v-else />
      </template>

      <template #cell-severity="{ row }">{{ !row.severity ? "Other" : row.severity }}</template>

      <template #cell-title="{ row }">{{ truncateText(row.title, 50) }}</template>

      <template #cell-description="{ row }">
        <span
          style="cursor: pointer; text-decoration: underline"
          class="text-primary"
          @click="showUpdateDetails(row)"
          >{{ truncateText(row.description, 50) }}</span
        >
      </template>

      <template #cell-date_installed="{ row }">{{ formatDate(row.date_installed) }}</template>
    </DataTable>
  </div>
</template>

<script>
// composition imports
import { ref, computed, watch, inject, onMounted } from "vue";
import { useQuasar } from "quasar";
import {
  fetchAgentUpdates,
  editAgentUpdate,
  bulkEditAgentUpdates,
  runAgentUpdateScan,
  runAgentUpdateInstall,
} from "@/api/winupdates";
import { notifySuccess } from "@/utils/notify";
import { truncateText } from "@/utils/format";

// ui imports
import ExportTableBtn from "@/components/ui/ExportTableBtn.vue";
import WinUpdateDialog from "@/components/ui/WinUpdateDialog.vue";
import { useClientsStore, useAgentsStore, useDashboardStore, useConfigStore } from "@/stores";
import Separator from "@/components/ui/Separator.vue";
import DataTable from "@/components/ui/DataTable.vue";
import Input from "@/components/ui/Input.vue";
import { Search, Circle, Check, ListChecks, Ban, AlertTriangle } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

// static data
const columns = [
  {
    name: "action",
    field: "action",
    align: "left",
  },
  {
    name: "installed",
    field: "installed",
    align: "left",
  },
  {
    name: "severity",
    label: "Severity",
    field: "severity",
    align: "left",
    sortable: true,
  },
  {
    name: "title",
    label: "Name",
    field: "title",
    align: "left",
    sortable: true,
  },
  {
    name: "description",
    label: "More Info",
    field: "description",
    align: "left",
    sortable: true,
  },
  {
    name: "date_installed",
    label: "Installed On",
    field: "date_installed",
    align: "left",
    sortable: true,
  },
];

export default {
  name: "WindowsUpdates",
  components: {




 DataTable,
 Input,



 UiButton,





 AlertTriangle,




 Ban,




 ListChecks,



 Check,


 Circle,

 Search,
 Separator, ExportTableBtn },
  setup() {
    // setup vuex
    const selectedAgent = computed(() => useClientsStore().selectedRow);
    const agentPlatform = computed(() => useAgentsStore().agentPlatform);
    const formatDate = computed(() => useConfigStore().formatDate);
    const dash_positive_color = computed(() => useDashboardStore().dashPositiveColor);
    const dash_negative_color = computed(() => useDashboardStore().dashNegativeColor);
    const dash_warning_color = computed(() => useDashboardStore().dashWarningColor);

    // setup quasar
    const $q = useQuasar();

    // inject function to refresh dashboard
    const refreshDashboard = inject("refreshDashboard");

    // setup win update tab component
    const updates = ref([]);
    const filter = ref("");
    const loading = ref(false);
    const selected = ref([]);
    const selectableCount = computed(
      () => selected.value.filter((row) => !row.installed).length,
    );

    async function getUpdates() {
      loading.value = true;
      updates.value = await fetchAgentUpdates(selectedAgent.value);
      loading.value = false;
    }

    async function editWinUpdate(pk, action) {
      loading.value = true;
      try {
        const result = await editAgentUpdate(pk, { action: action });
        await getUpdates(selectedAgent.value);
        notifySuccess(result);
        refreshDashboard();
      } catch (e) {
        console.error(e);
      }
      loading.value = false;
    }

    async function bulkEditWinUpdates(action) {
      const pks = selected.value
        .filter((row) => !row.installed)
        .map((row) => row.id);
      if (!pks.length) return;

      loading.value = true;
      try {
        const result = await bulkEditAgentUpdates({ action: action, pks: pks });
        selected.value = [];
        await getUpdates(selectedAgent.value);
        notifySuccess(result);
        refreshDashboard();
      } catch (e) {
        console.error(e);
      }
      loading.value = false;
    }

    async function updateScan() {
      loading.value = true;
      try {
        const result = await runAgentUpdateScan(selectedAgent.value);
        notifySuccess(result);
      } catch (e) {
        console.error(e);
      }
      loading.value = false;
    }

    async function installUpdates() {
      loading.value = true;
      try {
        const result = await runAgentUpdateInstall(selectedAgent.value);
        notifySuccess(result);
      } catch (e) {
        console.error(e);
      }
      loading.value = false;
    }

    function showUpdateDetails(update) {
      $q.dialog({
        component: WinUpdateDialog,
        componentProps: {
          title: update.title,
          dialogStyle: { width: "80vw", maxWidth: "85vw" },
          categories: update.categories,
          description: update.description,
          supportUrls: update.more_info_urls,
        },
      });
    }

    watch(selectedAgent, (newValue) => {
      selected.value = [];
      if (newValue) {
        getUpdates();
      }
    });

    // vue lifecycle hooks
    onMounted(() => {
      if (selectedAgent.value) getUpdates();
    });

    return {
      // reactive data
      updates,
      filter,
      loading,
      selected,
      selectableCount,
      selectedAgent,
      agentPlatform,
      dash_positive_color,
      dash_warning_color,
      dash_negative_color,

      // non-reactive data
      columns,

      // methods
      getUpdates,
      editWinUpdate,
      bulkEditWinUpdates,
      updateScan,
      installUpdates,
      showUpdateDetails,
      notifySuccess,
      truncateText,
      formatDate,
    };
  },
};
</script>
