<template>
  <div v-if="agentPlatform.toLowerCase() !== 'windows'" class="p-2">
    Only supported for Windows agents at this time
  </div>
  <DataTable
    v-else
    dense
    :rows="services"
    :columns="columns"
    sort-by="display_name"
    :filter="filter ?? ''"
    row-class="cursor-pointer"
    row-key="display_name"
    :page-size="0"
    :page-size-options="[0, 50, 100]"
    :loading="loading"
    @row-dblclick="showServiceDetail"
  >
    <template v-slot:top>
      <div class="flex items-center gap-2 pb-2">
        <UiButton variant="ghost" size="icon" aria-label="refresh" @click="getServices"><RefreshCw class="h-4 w-4" /></UiButton>
        <div class="flex-1 min-w-0"></div>
        <Search class="h-4 w-4 text-primary" />
        <Input v-model="filter" class="w-64" placeholder="Search" aria-label="Search" />
        <export-table-btn
          v-show="false"
          class="ml-2"
          :columns="columns"
          :data="services"
        />
      </div>
    </template>
    <template #row-menu="{ row }">
      <q-menu context-menu auto-close>
        <q-list dense style="min-width: 200px">
          <q-item clickable @click="sendServiceAction(row, 'start')">
            <q-item-section>Start</q-item-section>
          </q-item>
          <q-item clickable @click="sendServiceAction(row, 'stop')">
            <q-item-section>Stop</q-item-section>
          </q-item>
          <q-item clickable @click="sendServiceAction(row, 'restart')">
            <q-item-section>Restart</q-item-section>
          </q-item>
          <Separator />
          <q-item clickable @click="showServiceDetail(row)">
            <q-item-section>Service Details</q-item-section>
          </q-item>
          <Separator />
          <q-item clickable>
            <q-item-section>Close</q-item-section>
          </q-item>
        </q-list>
      </q-menu>
    </template>
    <template #cell-display_name="{ row }">
      <Settings />
      &nbsp;&nbsp;&nbsp;{{ truncateText(row.display_name, 30) }}
    </template>
    <template #cell-start_type="{ row }">{{
      row.start_type.toLowerCase() === "automatic" &&
      row.autodelay
        ? `${row.start_type} (Delayed)`
        : `${row.start_type}`
    }}</template>
    <template #cell-pid="{ row }">{{
      row.pid === 0 ? "" : row.pid
    }}</template>
    <template #cell-username="{ row }">{{
      row.username ? row.username : "LocalSystem"
    }}</template>
  </DataTable>
</template>

<script>
// composition imports
import { ref, onMounted } from "vue";
import { useQuasar } from "quasar";
import { openDialog } from "@/composables/dialog";
import { getAgentServices, sendAgentServiceAction } from "@/api/services";
import { notifySuccess } from "@/utils/notify";
import { truncateText } from "@/utils/format";

// ui imports
import ServiceDetail from "@/components/agents/remotebg/ServiceDetail.vue";
import ExportTableBtn from "@/components/ui/ExportTableBtn.vue";
import Separator from "@/components/ui/Separator.vue";
import DataTable from "@/components/ui/DataTable.vue";
import Input from "@/components/ui/Input.vue";
import { Search, Settings } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

// static data
const columns = [
  {
    name: "display_name",
    label: "Display Name",
    field: "display_name",
    align: "left",
    sortable: true,
  },
  {
    name: "name",
    label: "Name",
    field: "name",
    align: "left",
    sortable: true,
  },
  {
    name: "start_type",
    label: "Startup",
    field: "start_type",
    align: "left",
    sortable: true,
  },
  {
    name: "pid",
    label: "PID",
    field: "pid",
    align: "left",
    sortable: true,
  },
  {
    name: "status",
    label: "Status",
    field: "status",
    align: "left",
    sortable: true,
  },
  {
    name: "username",
    label: "Log On As",
    field: "username",
    align: "left",
    sortable: true,
  },
];

// static data
const startupOptions = [
  {
    label: "Automatic (Delayed Start)",
    value: "autodelay",
  },
  {
    label: "Automatic",
    value: "automatic",
  },
  {
    label: "Manual",
    value: "manual",
  },
  {
    label: "Disabled",
    value: "disabled",
  },
];

export default {
  name: "ServicesManager",
  components: {
    DataTable,

    Input,

    UiButton,

    Settings,

    Search,

    Separator,
    ExportTableBtn,
  },
  props: {
    agent_id: !String,
    agentPlatform: !String,
  },
  setup(props) {
    // quasar setup
    const $q = useQuasar();

    // services manager setup
    const services = ref([]);
    const filter = ref("");
    const loading = ref(false);

    function showServiceDetail(service) {
      openDialog(ServiceDetail, {
        componentProps: {
          service: service,
          agent_id: props.agent_id,
        },
      }).onOk(getServices);
    }

    async function getServices() {
      loading.value = true;
      services.value = await getAgentServices(props.agent_id);
      loading.value = false;
    }

    async function sendServiceAction(service, action) {
      loading.value = true;

      try {
        const result = await sendAgentServiceAction(
          props.agent_id,
          service.name,
          { sv_action: action }
        );
        notifySuccess(result);
        await getServices();
      } catch (e) {
        console.error(e);
      }
      loading.value = false;
    }

    // vue lifecycle hooks
    onMounted(() => {
      if (props.agentPlatform === "windows") getServices();
    });
    return {
      // reactive data
      services,
      filter,
      loading,

      // dialogs
      showServiceDetail,

      // non-reactive data
      columns,
      startupOptions,

      // methods
      getServices,
      sendServiceAction,
      truncateText,
    };
  },
};
</script>
