<template>
  <div v-if="!selectedAgent" class="p-2">No agent selected</div>
  <div v-else>
    <DataTable
      :rows="history"
      :columns="columns"
      :loading="loading"
      :filter="filter"
      :page-size="0"
      :page-size-options="[0, 50, 100]"
      sort-by="time"
      descending
      dense
    >
      <template v-slot:top>
        <div class="flex items-center gap-2 pb-2">
          <UiButton variant="ghost" size="icon" aria-label="refresh" @click="getHistory"><RefreshCw class="h-4 w-4" /></UiButton>
          <div class="flex-1 min-w-0" />
          <Search class="h-4 w-4 text-primary" />
          <Input v-model="filter" class="w-64" placeholder="Search" aria-label="Search history" />
          <export-table-btn :data="history" :columns="columns" />
        </div>
      </template>

      <template #cell-output="{ row }">
        <span
          style="cursor: pointer; text-decoration: underline"
          class="text-primary"
          @click="
            row.type === 'cmd_run'
              ? showCommandOutput(row.command, row.results)
              : showScriptOutput(row.script_results)
          "
          >Output
        </span>
      </template>

      <template #cell-time="{ row }">
        {{ formatDate(row.time) }}
      </template>
    </DataTable>
  </div>
</template>

<script>
// composition imports
import { notifyCreate } from "@/utils/notify";
import { ref, computed, watch, onMounted } from "vue";
import { useQuasar} from "quasar";
import { formatTableColumnText, truncateText } from "@/utils/format";
import { fetchAgentHistory } from "@/api/agents";
import { openDialog } from "@/composables/dialog";

// ui imports
import ScriptOutput from "@/components/checks/ScriptOutput.vue";
import ExportTableBtn from "@/components/ui/ExportTableBtn.vue";
import PreDialog from "@/components/ui/PreDialog.vue";
import DataTable from "@/components/ui/DataTable.vue";
import Input from "@/components/ui/Input.vue";
import { useClientsStore, useDashboardStore, useConfigStore } from "@/stores";
import { Search } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

// static data
const columns = [
  {
    name: "time",
    label: "Time",
    field: "time",
    align: "left",
    sortable: true,
  },
  {
    name: "type",
    label: "Action",
    field: "type",
    align: "left",
    sortable: true,
    format: (val) => formatTableColumnText(val),
  },
  /* {
    name: "status",
    label: "Status",
    field: "status",
    align: "left",
    sortable: true,
    format: (val, row) => formatTableColumnText(val),
  }, */
  {
    name: "command",
    label: "Script/Command",
    field: (row) => (row.type === "script_run" ? row.script_name : row.command),
    align: "left",
    sortable: true,
    format: (val) => truncateText(val, 30),
  },
  {
    name: "username",
    label: "Initiated By",
    field: "username",
    align: "left",
    sortable: true,
  },
  {
    name: "output",
    label: "Output",
    field: "output",
    align: "left",
    sortable: true,
  },
];

export default {
  name: "HistoryTab",
  components: {
    DataTable,
    Input,
    UiButton,
    Search,
    ExportTableBtn,
  },
  setup() {
    const $q = useQuasar();
    const selectedAgent = computed(() => useClientsStore().selectedRow);
    const tabHeight = computed(() => useDashboardStore().tabHeight);
    const formatDate = computed(() => useConfigStore().formatDate);

    // setup main history functionality
    const history = ref([]);
    const loading = ref(false);
    const filter = ref("");

    async function getHistory() {
      loading.value = true;
      history.value = await fetchAgentHistory(selectedAgent.value);
      loading.value = false;
    }

    watch(selectedAgent, (newValue) => {
      if (newValue) {
        getHistory();
      }
    });

    // quasar dialogs
    function showScriptOutput(output) {
      if (!output) {
        notifyCreate({
          message: "No output is available yet",
          type: "negative",
        });
        return;
      }
      openDialog(ScriptOutput, {
        componentProps: {
          scriptInfo: output,
        },
      });
    }

    function showCommandOutput(title, output) {
      $q.dialog({
        component: PreDialog,
        componentProps: {
          title: title,
          dialogStyle: "width: 70vw; max-width: 80vw",
          message: output,
        },
      });
    }

    // vue component hooks
    onMounted(() => {
      if (selectedAgent.value) getHistory();
    });

    return {
      // reactive
      history,
      loading,
      tabHeight,
      filter,

      // non-reactive data
      columns,

      // methods
      formatDate,
      showScriptOutput,
      showCommandOutput,
      getHistory,
      truncateText,

      // computed
      selectedAgent,
    };
  },
};
</script>
