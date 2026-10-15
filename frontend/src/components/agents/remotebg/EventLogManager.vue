<template>
  <div v-if="agentPlatform.toLowerCase() !== 'windows'" class="p-2">
    Only supported for Windows agents at this time
  </div>
  <div v-else>
    <div class="row pt-2 pl-2">
      <div class="col-2">
        <q-select
          dense
          options-dense
          outlined
          v-model="days"
          :options="lastDaysOptions"
          :label="showDays"
        />
      </div>
      <div class="col-7"></div>
      <div class="col-3">
        <code v-if="events"
          >{{ logType }} log total records: {{ events.length }}</code
        >
      </div>
    </div>
    <DataTable
      dense
      :rows="events"
      :columns="columns"
      :filter="filter ?? ''"
      row-key="uid"
      :page-size="0"
      :page-size-options="[0, 50, 100]"
      :loading="loading"
      sort-by="record"
      descending
    >
      <template #top>
        <div class="flex items-center gap-2 pb-2 flex-wrap">
          <UiButton variant="ghost" size="icon" aria-label="refresh" @click="getEventLog"><RefreshCw class="h-4 w-4" /></UiButton>
          <div class="flex-1 min-w-0" />
          <q-radio
            v-model="logType"
            color="cyan"
            val="Application"
            label="Application"
            @update:model-value="getEventLog"
          />
          <q-radio v-model="logType" color="cyan" val="System" label="System" />
          <q-radio
            v-model="logType"
            color="cyan"
            val="Security"
            label="Security"
          />
          <div class="flex-1 min-w-0" />
          <Search class="h-4 w-4" />
          <Input v-model="filter" class="w-64" placeholder="Search" aria-label="Event log durchsuchen" />
          <export-table-btn
            v-show="false"
            class="ml-2"
            :columns="columns"
            :data="events"
          />
        </div>
      </template>
      <template #cell-message="{ row }">
        <span
          style="cursor: pointer; text-decoration: underline"
          class="text-primary"
          @click="showEventMessage(row.message)"
          >{{ truncateText(row.message, 30) }}</span
        >
      </template>
    </DataTable>
  </div>
</template>

<script>
// composition imports
import { ref, computed, watch, onMounted } from "vue";
import { useQuasar } from "quasar";
import { fetchAgentEventLog } from "@/api/agents";
import { truncateText } from "@/utils/format";
import { openDialog } from "@/composables/dialog";

// ui imports
import ExportTableBtn from "@/components/ui/ExportTableBtn.vue";
import PreDialog from "@/components/ui/PreDialog.vue";
import DataTable from "@/components/ui/DataTable.vue";
import Input from "@/components/ui/Input.vue";
import { Search } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

// static data
const columns = [
  {
    name: "eventType",
    label: "Type",
    field: "eventType",
    align: "left",
    sortable: true,
  },
  {
    name: "source",
    label: "Source",
    field: "source",
    align: "left",
    sortable: true,
  },
  {
    name: "eventID",
    label: "Event ID",
    field: "eventID",
    align: "left",
    sortable: true,
  },
  { name: "time", label: "Time", field: "time", align: "left", sortable: true },
  {
    name: "message",
    label: "Message (click to view full)",
    field: "message",
    align: "left",
    sortable: true,
  },
];

const lastDaysOptions = [1, 2, 3, 4, 5, 10, 30, 60, 90, 180, 360, 9999];

export default {
  name: "EventLogManager",
  components: {
    DataTable,
    Input,
    UiButton,

    Search,
    ExportTableBtn,
  },
  props: {
    agent_id: !String,
    agentPlatform: !String,
  },
  setup(props) {
    // quasar setup
    const $q = useQuasar();

    // eventlog manager
    const events = ref([]);
    const logType = ref("Application");
    const days = ref(1);
    const filter = ref("");
    const loading = ref(false);

    const showDays = computed(() => `Show last ${days.value} days`);

    watch([logType, days], getEventLog);

    async function getEventLog() {
      loading.value = true;
      events.value = await fetchAgentEventLog(
        props.agent_id,
        logType.value,
        days.value,
      );
      loading.value = false;
    }

    function showEventMessage(message) {
      openDialog(PreDialog, {
        componentProps: {
          dialogStyle: "width: 85vw; max-width: 90vw",
          message: message,
        },
      });
    }

    // vue lifecycle hooks
    onMounted(() => {
      if (props.agentPlatform === "windows") getEventLog();
    });

    return {
      // reactive data
      events,
      logType,
      days,
      filter,
      showDays,
      loading,

      // non-reactive data
      columns,
      lastDaysOptions,

      // methods
      getEventLog,
      showEventMessage,
      truncateText,
    };
  },
};
</script>
