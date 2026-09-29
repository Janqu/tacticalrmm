<template>
  <Card>
    <q-bar v-if="modal">
      <UiButton variant="ghost" size="icon" aria-label="refresh" class="q-mr-sm" @click="search"><RefreshCw class="h-4 w-4" /></UiButton>
      <q-space />Audit Manager
      <q-space />
      <Tooltip :content="&quot;Close&quot;">
        <template #trigger>
        <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup ><X class="h-4 w-4" /></UiButton>
        </template>
      </Tooltip>
    </q-bar>
    <q-table
      :title="modal ? 'Audit Logs' : ''"
      :rows="auditLogs"
      :columns="columns"
      class="tabs-tbl-sticky"
      :table-class="{
        'table-bgcolor': !$q.dark.isActive,
        'table-bgcolor-dark': $q.dark.isActive,
      }"
      :style="{
        'max-height': tabHeight ? tabHeight : `${$q.screen.height - 33}px`,
      }"
      row-key="id"
      dense
      binary-state-sort
      v-model:pagination="pagination"
      @request="onRequest"
      :rows-per-page-options="[25, 50, 100, 500, 1000]"
      :no-data-label="tableNoDataText"
      virtual-scroll
      :loading="loading"
      @row-click="openAuditDetail"
    >
      <template #top>
        <UiButton variant="ghost" size="icon" aria-label="refresh" v-if="agent" class="q-pr-sm" @click="search"><RefreshCw class="h-4 w-4" /></UiButton>
        <q-option-group
          v-if="!agent"
          v-model="filterType"
          class="q-pr-sm"
          :options="filterTypeOptions"
          color="primary"
        />
        <tactical-dropdown
          v-if="filterType === 'agents' && !agent"
          v-model="agentFilter"
          class="q-pr-sm"
          style="width: 200px"
          :options="agentOptions"
          label="Agent"
          clearable
          map-options
          multiple
          filled
          filterable
        />
        <tactical-dropdown
          v-if="filterType === 'clients' && !agent"
          v-model="clientFilter"
          class="q-pr-sm"
          style="width: 200px"
          :options="clientOptions"
          label="Clients"
          clearable
          multiple
          filled
          map-options
          filterable
        />
        <tactical-dropdown
          v-model="userFilter"
          class="q-pr-sm"
          style="width: 200px"
          :options="userOptions"
          label="Users"
          clearable
          filled
          multiple
        />
        <tactical-dropdown
          v-model="actionFilter"
          class="q-pr-sm"
          style="width: 200px"
          :options="actionOptions"
          label="Action"
          clearable
          filled
          multiple
          map-options
        />
        <tactical-dropdown
          v-if="!agent"
          v-model="objectFilter"
          class="q-pr-sm"
          style="width: 200px"
          :options="objectOptions"
          label="Object"
          clearable
          filled
          multiple
          map-options
        />
        <tactical-dropdown
          v-model="timeFilter"
          class="q-pr-sm"
          style="width: 200px"
          :options="timeOptions"
          label="Time"
          filled
          map-options
        />
        <UiButton variant="default" v-if="!agent" @click="search">Search</UiButton>

        <q-space />
        <export-table-btn :data="auditLogs" :columns="columns" />
      </template>
      <template #body-cell-action="props">
        <q-td :props="props">
          <div>
            <q-badge
              :color="formatActionColor(props.value)"
              :label="props.value"
            />
          </div>
        </q-td>
      </template>
      <template #body-cell-client="props">
        <q-td :props="props">
          <span v-if="props.value">{{ props.value.client_name }}</span>
        </q-td>
      </template>
      <template #body-cell-site="props">
        <q-td :props="props">
          <span v-if="props.value">{{ props.value.name }}</span>
        </q-td>
      </template>

      <template #body-cell-entry_time="props">
        <q-td :props="props">
          {{ formatDate(props.value) }}
        </q-td>
      </template>
    </q-table>
  </Card>
</template>

<script>
// composition imports
import { ref, computed, watch, onMounted } from "vue";
import { useClientDropdown } from "@/composables/clients";
import { useAgentDropdown } from "@/composables/agents";
import { useUserDropdown } from "@/composables/accounts";
import { useQuasar } from "quasar";
import { fetchAuditLog } from "@/api/logs";
import { formatTableColumnText } from "@/utils/format";

// ui imported
import AuditLogDetailModal from "@/components/logs/AuditLogDetailModal.vue";
import ExportTableBtn from "@/components/ui/ExportTableBtn.vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import TacticalDropdown from "@/components/ui/TacticalDropdown.vue";
import { useDashboardStore, useConfigStore } from "@/stores";
import Card from "@/components/ui/Card.vue";
import UiButton from "@/components/ui/Button.vue";

// static data
const columns = [
  {
    name: "entry_time",
    label: "Time",
    field: "entry_time",
    align: "left",
    sortable: true,
  },
  {
    name: "username",
    label: "Username",
    field: "username",
    align: "left",
    sortable: true,
  },
  {
    name: "agent",
    label: "Agent",
    field: "agent",
    align: "left",
    sortable: true,
  },
  {
    name: "client",
    label: "Client",
    field: "site",
    align: "left",
    sortable: true,
  },
  { name: "site", label: "Site", field: "site", align: "left", sortable: true },
  {
    name: "action",
    label: "Action",
    field: "action",
    align: "left",
    sortable: true,
    format: (val) => formatTableColumnText(val),
  },
  {
    name: "object_type",
    label: "Object",
    field: "object_type",
    align: "left",
    sortable: true,
    format: (val) => formatTableColumnText(val),
  },
  {
    name: "message",
    label: "Message",
    field: "message",
    align: "left",
    sortable: true,
  },
  {
    name: "client_ip",
    label: "Client IP",
    field: "ip_address",
    align: "left",
    sortable: true,
  },
];

const agentActionOptions = [
  { value: "add", label: "Add Object" },
  { value: "modify", label: "Modify Object" },
  { value: "execute_command", label: "Execute Command" },
  { value: "execute_script", label: "Execute Script" },
  { value: "remote_session", label: "Remote Session" },
  { value: "url_action", label: "URL Action" },
  { value: "ai_chat_tool", label: "AI Chat Tool" },
];

const actionOptions = [
  { value: "agent_install", label: "Agent Installs" },
  { value: "ai_chat_tool", label: "AI Chat Tool" },
  { value: "bulk_action", label: "Bulk Actions" },
  { value: "delete", label: "Delete Object" },
  { value: "failed_login", label: "Failed User login" },
  { value: "login", label: "User Login" },
  { value: "modify", label: "Modify Object" },
  { value: "task_run", label: "Task Run Results" },
];

const objectOptions = [
  { value: "agent", label: "Agent" },
  { value: "automatedtask", label: "Automated Task" },
  { value: "bulk", label: "Bulk Actions" },
  { value: "coresettings", label: "Core Settings" },
  { value: "check", label: "Check" },
  { value: "client", label: "Client" },
  { value: "policy", label: "Policy" },
  { value: "site", label: "Site" },
  { value: "script", label: "Script" },
  { value: "user", label: "User" },
  { value: "winupdatepolicy", label: "Patch Policy" },
  { value: "alerttemplate", label: "Alert Template" },
  { value: "role", label: "Role" },
  { value: "urlaction", label: "URL Action" },
  { value: "keystore", label: "Global Key Store" },
  { value: "customfield", label: "Custom Field" },
  { value: "schedule", label: "Schedule" },
  { value: "reportschedule", label: "Report Schedule" },
];

const timeOptions = [
  { value: 1, label: "1 Day Ago" },
  { value: 7, label: "1 Week Ago" },
  { value: 30, label: "30 Days Ago" },
  { value: 90, label: "3 Months Ago" },
  { value: 180, label: "6 Months Ago" },
  { value: 365, label: "1 Year Ago" },
  { value: 0, label: "Everything" },
];

const filterTypeOptions = [
  {
    label: "Clients",
    value: "clients",
  },
  {
    label: "Agents",
    value: "agents",
  },
];

export default {
  name: "AuditManager",
  components: {

 UiButton,
 Card, TacticalDropdown, ExportTableBtn ,
    Tooltip,},
  props: {
    agent: String,
    tabHeight: String,
    modal: {
      type: Boolean,
      default: false,
    },
  },
  setup(props) {
    // setup vuex
    const formatDate = computed(() => useConfigStore().formatDate);
    const dash_positive_color = computed(() => useDashboardStore().dashPositiveColor);
    const dash_negative_color = computed(() => useDashboardStore().dashNegativeColor);
    const dash_warning_color = computed(() => useDashboardStore().dashWarningColor);

    // setup dropdowns
    const { clientOptions, getClientOptions } = useClientDropdown();
    const { agentOptions, getAgentOptions } = useAgentDropdown();
    const { userOptions, getUserOptions } = useUserDropdown();

    // setup main audit log functionality
    const auditLogs = ref([]);
    const agentFilter = ref(null);
    const userFilter = ref(null);
    const actionFilter = ref(null);
    const clientFilter = ref(null);
    const objectFilter = ref(null);
    const timeFilter = ref(7);
    const filterType = ref("clients");
    const loading = ref(false);
    const searched = ref(false);

    const pagination = ref({
      rowsPerPage: 25,
      rowsNumber: null,
      sortBy: "entry_time",
      descending: true,
      page: 1,
    });

    async function search() {
      loading.value = true;
      searched.value = true;

      const data = {
        pagination: pagination.value,
      };

      if (agentFilter.value && agentFilter.value.length > 0)
        data["agentFilter"] = agentFilter.value;
      else if (clientFilter.value && clientFilter.value.length > 0)
        data["clientFilter"] = clientFilter.value;
      if (userFilter.value && userFilter.value.length > 0)
        data["userFilter"] = userFilter.value;
      if (timeFilter.value) data["timeFilter"] = timeFilter.value;
      if (actionFilter.value && actionFilter.value.length > 0)
        data["actionFilter"] = actionFilter.value;
      if (objectFilter.value && objectFilter.value.length > 0)
        data["objectFilter"] = objectFilter.value;
      try {
        const { audit_logs, total } = await fetchAuditLog(data);
        auditLogs.value = audit_logs;
        pagination.value.rowsNumber = total;
      } catch (e) {}

      loading.value = false;
    }

    function onRequest(data) {
      const { page, rowsPerPage, sortBy, descending } = data.pagination;

      pagination.value.page = page;
      pagination.value.rowsPerPage = rowsPerPage;
      pagination.value.sortBy = sortBy;
      pagination.value.descending = descending;

      search();
    }

    // audit detail modal
    const { dialog } = useQuasar();
    function openAuditDetail(evt, log) {
      dialog({
        component: AuditLogDetailModal,
        componentProps: {
          log,
        },
      });
    }

    function formatActionColor(action) {
      switch (action.toLowerCase()) {
        case "modify":
          return dash_warning_color.value;
        case "add":
        case "agent_install":
          return dash_positive_color.value;
        case "delete":
        case "failed_login":
          return dash_negative_color.value;
        case "ai_chat_tool":
          return "purple";
        default:
          return "primary";
      }
    }

    // watchers
    watch(filterType, () => {
      agentFilter.value = null;
      clientFilter.value = null;
    });

    if (props.agent) {
      agentFilter.value = [props.agent];
      watch([userFilter, actionFilter, timeFilter], search);
      watch(
        () => props.agent,
        (newValue) => {
          if (newValue) {
            agentFilter.value = [props.agent];
            search();
          }
        },
      );
    }

    // vue component hooks
    onMounted(() => {
      if (!props.agent) {
        getClientOptions();
        getAgentOptions();
      } else {
        search();
      }

      getUserOptions(true);
    });

    return {
      // data
      auditLogs,
      agentFilter,
      userFilter,
      actionFilter,
      clientFilter,
      objectFilter,
      timeFilter,
      filterType,
      loading,
      searched,
      pagination,
      userOptions,

      // non-reactive data
      clientOptions,
      agentOptions,
      columns,
      actionOptions: props.agent
        ? [...agentActionOptions]
        : [...agentActionOptions, ...actionOptions],
      objectOptions,
      timeOptions,
      filterTypeOptions,

      //computed
      tableNoDataText: computed(() =>
        searched.value
          ? "No data found. Try to refine you search"
          : "Click search to find audit logs",
      ),

      // methods
      search,
      onRequest,
      openAuditDetail,
      formatActionColor,
      formatDate,
    };
  },
};
</script>
