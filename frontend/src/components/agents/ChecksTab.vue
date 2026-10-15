<template>
  <div v-if="!selectedAgent" class="q-pa-sm">No agent selected</div>
  <div v-else>
    <q-table
      dense
      :table-class="{
        'table-bgcolor': !$q.dark.isActive,
        'table-bgcolor-dark': $q.dark.isActive,
      }"
      class="tabs-tbl-sticky"
      :style="{ 'max-height': tabHeight }"
      :rows="checks"
      :columns="columns"
      row-key="id"
      binary-state-sort
      v-model:pagination="pagination"
      :loading="loading"
      :rows-per-page-options="[0]"
      virtual-scroll
      no-data-label="No checks"
    >
      <template v-slot:loading>
        <q-inner-loading showing color="primary" />
      </template>

      <!-- table top slot -->
      <template v-slot:top>
        <UiButton variant="ghost" size="icon" aria-label="refresh" class="q-mr-sm" @click="getChecks"><RefreshCw class="h-4 w-4" /></UiButton>
        <q-btn-dropdown
          icon="add"
          label="New"
          no-caps
          dense
          flat
          class="q-mr-md"
        >
          <q-list dense style="min-width: 200px">
          <q-item clickable v-close-popup @click="showCheckModal('hardware')">
            <q-item-section side><HardDrive class="h-3 w-3" /></q-item-section>
            <q-item-section>Hardware-Zustand</q-item-section>
          </q-item>
            <q-item
              v-if="agentPlatform === 'windows'"
              clickable
              v-close-popup
              @click="showCheckModal('diskspace')"
            >
              <q-item-section side>
                <HardDrive class="h-3 w-3" />
              </q-item-section>
              <q-item-section>Disk Space Check</q-item-section>
            </q-item>
            <q-item clickable v-close-popup @click="showCheckModal('ping')">
              <q-item-section side>
                <Network class="h-3 w-3" />
              </q-item-section>
              <q-item-section>Ping Check</q-item-section>
            </q-item>
            <q-item
              v-if="agentPlatform === 'windows'"
              clickable
              v-close-popup
              @click="showCheckModal('cpuload')"
            >
              <q-item-section side>
                <Cpu class="h-3 w-3" />
              </q-item-section>
              <q-item-section>CPU Load Check</q-item-section>
            </q-item>
            <q-item
              v-if="agentPlatform === 'windows'"
              clickable
              v-close-popup
              @click="showCheckModal('memory')"
            >
              <q-item-section side>
                <MemoryStick class="h-3 w-3" />
              </q-item-section>
              <q-item-section>Memory Check</q-item-section>
            </q-item>
            <q-item
              v-if="agentPlatform === 'windows'"
              clickable
              v-close-popup
              @click="showCheckModal('winsvc')"
            >
              <q-item-section side>
                <Settings class="h-3 w-3" />
              </q-item-section>
              <q-item-section>Windows Service Check</q-item-section>
            </q-item>
            <q-item clickable v-close-popup @click="showCheckModal('script')">
              <q-item-section side>
                <Terminal class="h-3 w-3" />
              </q-item-section>
              <q-item-section>Script Check</q-item-section>
            </q-item>
            <q-item
              v-if="agentPlatform === 'windows'"
              clickable
              v-close-popup
              @click="showCheckModal('eventlog')"
            >
              <q-item-section side>
                <ClipboardList class="h-3 w-3" />
              </q-item-section>
              <q-item-section>Event Log Check</q-item-section>
            </q-item>
          </q-list>
        </q-btn-dropdown>
        <UiButton variant="ghost" @click="runChecks" class="q-mr-md"><Play class="h-4 w-4" />Run Checks Now</UiButton>
        <UiButton variant="ghost" @click="resetAllChecks"><RotateCcw class="h-4 w-4" />Reset All Checks Status</UiButton>
      </template>

      <!-- header slots -->
      <template v-slot:header-cell-smsalert="props">
        <q-th auto-width :props="props">
          <Tooltip :content="&quot;SMS Alert&quot;">
            <template #trigger>
            <Smartphone class="h-[1.5em] w-[1.5em]" />
            </template>
          </Tooltip>
        </q-th>
      </template>
      <template v-slot:header-cell-emailalert="props">
        <q-th auto-width :props="props">
          <Tooltip :content="&quot;Email Alert&quot;">
            <template #trigger>
            <Mail class="h-[1.5em] w-[1.5em]" />
            </template>
          </Tooltip>
        </q-th>
      </template>
      <template v-slot:header-cell-dashboardalert="props">
        <q-th auto-width :props="props">
          <Tooltip :content="&quot;Dashboard Alert&quot;">
            <template #trigger>
            <Bell class="h-[1.5em] w-[1.5em]" />
            </template>
          </Tooltip>
        </q-th>
      </template>
      <template v-slot:header-cell-statusicon="props">
        <q-th auto-width :props="props"></q-th>
      </template>
      <template v-slot:header-cell-policystatus="props">
        <q-th auto-width :props="props"></q-th>
      </template>

      <!-- body slots -->
      <template v-slot:body="props">
        <q-tr
          :props="props"
          class="cursor-pointer"
          @dblclick="showCheckModal(props.row.check_type, props.row)"
        >
          <!-- context menu -->
          <q-menu context-menu>
            <q-list dense style="min-width: 200px">
          <q-item clickable v-close-popup @click="showCheckModal('hardware')">
            <q-item-section side><HardDrive class="h-3 w-3" /></q-item-section>
            <q-item-section>Hardware-Zustand</q-item-section>
          </q-item>
              <q-item
                clickable
                v-close-popup
                @click="showCheckModal(props.row.check_type, props.row)"
                :disable="!!props.row.policy"
              >
                <q-item-section side>
                  <Pencil />
                </q-item-section>
                <q-item-section>Edit</q-item-section>
              </q-item>
              <q-item
                clickable
                v-close-popup
                @click="deleteCheck(props.row)"
                :disable="!!props.row.policy"
              >
                <q-item-section side>
                  <Trash2 />
                </q-item-section>
                <q-item-section>Delete</q-item-section>
              </q-item>
              <q-separator></q-separator>
              <q-item
                clickable
                v-close-popup
                @click="resetCheckStatus(props.row)"
              >
                <q-item-section side>
                  <Info />
                </q-item-section>
                <q-item-section>Reset Check Status</q-item-section>
              </q-item>
              <q-separator></q-separator>
              <q-item clickable v-close-popup>
                <q-item-section>Close</q-item-section>
              </q-item>
            </q-list>
          </q-menu>
          <!-- tds -->
          <!-- text alert -->
          <q-td>
            <q-checkbox
              v-if="
                props.row.alert_template &&
                props.row.alert_template.always_text != null
              "
              v-model="props.row.alert_template.always_text"
              disable
              dense
            >
              <q-tooltip>
                Setting is overridden by alert template:
                {{ props.row.alert_template.name }}
              </q-tooltip>
            </q-checkbox>

            <q-checkbox
              v-else
              dense
              @update:model-value="
                editCheck(props.row, { text_alert: !props.row.text_alert })
              "
              v-model="props.row.text_alert"
              :disable="!!props.row.policy"
            />
          </q-td>
          <!-- email alert -->
          <q-td>
            <q-checkbox
              v-if="
                props.row.alert_template &&
                props.row.alert_template.always_email != null
              "
              v-model="props.row.alert_template.always_email"
              disable
              dense
            >
              <q-tooltip>
                Setting is overridden by alert template:
                {{ props.row.alert_template.name }}
              </q-tooltip>
            </q-checkbox>

            <q-checkbox
              v-else
              dense
              @update:model-value="
                editCheck(props.row, { email_alert: !props.row.email_alert })
              "
              v-model="props.row.email_alert"
              :disable="!!props.row.policy"
            />
          </q-td>
          <!-- dashboard alert -->
          <q-td>
            <q-checkbox
              v-if="
                props.row.alert_template &&
                props.row.alert_template.always_alert !== null
              "
              v-model="props.row.alert_template.always_alert"
              disable
              dense
            >
              <q-tooltip>
                Setting is overridden by alert template:
                {{ props.row.alert_template.name }}
              </q-tooltip>
            </q-checkbox>

            <q-checkbox
              v-else
              dense
              @update:model-value="
                editCheck(props.row, {
                  dashboard_alert: !props.row.dashboard_alert,
                })
              "
              v-model="props.row.dashboard_alert"
              :disable="!!props.row.policy"
            />
          </q-td>
          <!-- policy check icon -->
          <q-td v-if="props.row.policy">
            <Tooltip :content="&quot;This check is managed by a policy&quot;">
              <template #trigger>
              <FileLock style="font-size: 1.3rem" />
              </template>
            </Tooltip>
          </q-td>
          <q-td v-else-if="props.row.overridden_by_policy">
            <Tooltip :content="&quot;This check is overriden by a policy&quot;">
              <template #trigger>
              <XCircle style="font-size: 1.3rem" />
              </template>
            </Tooltip>
          </q-td>
          <q-td v-else></q-td>
          <!-- status icon -->
          <q-td v-if="props.row.check_type === 'hardware'">
            <q-badge :color="hardwareCheckStatus(props.row).tone" :text-color="hardwareCheckStatus(props.row).tone === 'warning' ? 'black' : 'white'" :label="hardwareCheckStatus(props.row).label">
              <q-tooltip>{{ hardwareCheckStatus(props.row).summary }}</q-tooltip>
            </q-badge>
          </q-td>
          <q-td v-else-if="Object.keys(props.row.check_result).length === 0"></q-td>
          <q-td v-else-if="props.row.check_result.status === 'passing'">
            <Tooltip :content="&quot;Passing&quot;">
              <template #trigger>
              <CheckCircle2 style="font-size: 1.3rem" />
              </template>
            </Tooltip>
          </q-td>
          <q-td v-else-if="props.row.check_result.status === 'failing'">
            <Info v-if="getAlertSeverity(props.row) === 'info'" style="font-size: 1.3rem" />
            <AlertTriangle v-else-if="getAlertSeverity(props.row) === 'warning'" style="font-size: 1.3rem" />
            <AlertOctagon v-else
               style="font-size: 1.3rem" />
          </q-td>
          <q-td v-else></q-td>
          <!-- check description -->
          <q-td>
            <span>
              {{ truncateText(props.row.readable_desc, 40) }}
              <q-tooltip v-if="props.row.readable_desc.length > 40">{{
                props.row.readable_desc
              }}</q-tooltip>
            </span></q-td
          >
          <!-- more info -->
          <q-td>
            <span
              v-if="props.row.check_result.id"
              style="cursor: pointer; text-decoration: underline"
              class="text-primary"
              @click="showCheckGraphModal(props.row)"
              >Show Run History</span
            >
            &nbsp;&nbsp;&nbsp;
            <span
              v-if="
                props.row.check_type === 'ping' && props.row.check_result.id
              "
              style="cursor: pointer; text-decoration: underline"
              class="text-primary"
              @click="showPingInfo(props.row)"
              >{{
                grep(props.row.check_result.more_info, [
                  "transmitted",
                  "received",
                  "packet loss",
                ])
              }}</span
            >
            <span
              v-else-if="
                props.row.check_type === 'script' && props.row.check_result.id
              "
              style="cursor: pointer; text-decoration: underline"
              class="text-primary"
              @click="showScriptOutput(props.row.check_result)"
              >{{ processOutput(props.row.check_result) }}</span
            >
            <span
              v-else-if="
                props.row.check_type === 'eventlog' && props.row.check_result.id
              "
              style="cursor: pointer; text-decoration: underline"
              class="text-primary"
              @click="showEventInfo(props.row)"
              >Last Output</span
            >
            <span
              v-else-if="
                ['diskspace', 'cpuload', 'memory', 'hardware'].includes(
                  props.row.check_type,
                ) ||
                (props.row.check_type === 'winsvc' && props.row.check_result.id)
              "
              >{{ props.row.check_result.more_info }}</span
            >
          </q-td>
          <q-td>{{
            props.row.check_result.last_run
              ? formatDate(props.row.check_result.last_run)
              : "Never"
          }}</q-td>
          <q-td v-if="props.row.assignedtasks.length > 1"
            >{{ props.row.assignedtasks.length }} Tasks</q-td
          >
          <q-td v-else-if="props.row.assignedtasks.length === 1">{{
            props.row.assignedtasks[0].name
          }}</q-td>
          <q-td v-else></q-td>
        </q-tr>
      </template>
    </q-table>
  </div>
</template>

<script>
// composition imports
import { ref, computed, watch, inject, onMounted } from "vue";
import { useQuasar } from "quasar";
import { hardwareCheckStatus } from "@/utils/hardwareChecks";
import {
  updateCheck,
  removeCheck,
  resetCheck,
  resetAllChecksStatus,
  runAgentChecks,
} from "@/api/checks";
import { fetchAgentChecks } from "@/api/agents";
import { truncateText } from "@/utils/format";
import { notifySuccess, notifyWarning } from "@/utils/notify";

// ui imports
import DiskSpaceCheck from "@/components/checks/DiskSpaceCheck.vue";
import MemCheck from "@/components/checks/MemCheck.vue";
import CpuLoadCheck from "@/components/checks/CpuLoadCheck.vue";
import HardwareCheck from "@/components/checks/HardwareCheck.vue";
import PingCheck from "@/components/checks/PingCheck.vue";
import WinSvcCheck from "@/components/checks/WinSvcCheck.vue";
import EventLogCheck from "@/components/checks/EventLogCheck.vue";
import ScriptCheck from "@/components/checks/ScriptCheck.vue";
import ScriptOutput from "@/components/checks/ScriptOutput.vue";
import EventLogCheckOutput from "@/components/checks/EventLogCheckOutput.vue";
import CheckGraph from "@/components/graphs/CheckGraph.vue";
import PreDialog from "@/components/ui/PreDialog.vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { openDialog } from "@/composables/dialog";
import { useClientsStore, useAgentsStore, useDashboardStore, useConfigStore } from "@/stores";
import { HardDrive, Network, Cpu, MemoryStick, Settings, Terminal, ClipboardList, Smartphone, Mail, Bell, Pencil, Trash2, Info, FileLock, XCircle, CheckCircle2, AlertTriangle, AlertOctagon } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

// static data
const columns = [
  { name: "smsalert", field: "text_alert", align: "left" },
  { name: "emailalert", field: "email_alert", align: "left" },
  { name: "dashboardalert", field: "dashboard_alert", align: "left" },
  { name: "policystatus", align: "left" },
  { name: "statusicon", align: "left" },
  {
    name: "desc",
    field: "readable_desc",
    label: "Description",
    align: "left",
    sortable: true,
  },
  {
    name: "moreinfo",
    label: "More Info",
    field: "more_info",
    align: "left",
    sortable: true,
  },
  {
    name: "datetime",
    label: "Last Run",
    field: "last_run",
    align: "left",
    sortable: true,
  },
  {
    name: "assignedtasks",
    label: "Assigned Tasks",
    field: "assigned_task",
    align: "left",
    sortable: true,
  },
];

export default {
  components: {


















 UiButton,

















 AlertOctagon,
















 AlertTriangle,















 CheckCircle2,














 XCircle,













 FileLock,












 Info,











 Trash2,










 Pencil,









 Bell,








 Mail,







 Smartphone,






 ClipboardList,





 Terminal,




 Settings,



 MemoryStick,


 Cpu,

 Network,
 HardDrive, Tooltip },
  name: "ChecksTab",
  setup() {
    // setup vuex
    const selectedAgent = computed(() => useClientsStore().selectedRow);
    const tabHeight = computed(() => useDashboardStore().tabHeight);
    const agentPlatform = computed(() => useAgentsStore().agentPlatform);
    const formatDate = computed(() => useConfigStore().formatDate);
    const dash_info_color = computed(() => useDashboardStore().dashInfoColor);
    const dash_positive_color = computed(() => useDashboardStore().dashPositiveColor);
    const dash_negative_color = computed(() => useDashboardStore().dashNegativeColor);
    const dash_warning_color = computed(() => useDashboardStore().dashWarningColor);

    // setup quasar
    const $q = useQuasar();

    // inject function to refresh dashboard
    const refreshDashboard = inject("refreshDashboard");

    // setup checks tab logic
    const checks = ref([]);
    const loading = ref(false);
    const pagination = ref({
      rowsPerPage: 0,
      sortBy: "status",
      descending: false,
    });

    // TODO this will break when we add translations
    function grep(text, stringsToMatch) {
      try {
        const lines = text.split("\n");
        const matched = [];

        for (const line of lines) {
          if (stringsToMatch.every((str) => line.includes(str))) {
            matched.push(line);
          }
        }

        return matched.length > 0 ? matched.join("\n") : "Last Output";
      } catch (e) {
        console.error(e);
        return "Last Output";
      }
    }

    function processOutput(result) {
      try {
        if (result.stdout && result.stdout.trim() !== "") {
          return result.stdout.substring(0, 60);
        } else if (result.stderr && result.stderr.trim() !== "") {
          return result.stderr.substring(0, 60);
        } else {
          return "Last Output";
        }
      } catch (e) {
        console.error(e);
        return "Last Output";
      }
    }

    function getAlertSeverity(check) {
      if (check.check_result.alert_severity) {
        return check.check_result.alert_severity;
      } else {
        return check.alert_severity;
      }
    }

    async function runChecks() {
      try {
        const data = await runAgentChecks(selectedAgent.value);
        notifySuccess(data);
      } catch (e) {
        console.error(e);
      }
    }

    async function getChecks() {
      loading.value = true;
      checks.value = await fetchAgentChecks(selectedAgent.value);
      loading.value = false;
    }

    async function editCheck(check, data) {
      if (check.policy) return;

      loading.value = false;
      try {
        const result = await updateCheck(check.id, data);
        await getChecks();
        notifySuccess(result);
      } catch (e) {
        console.error(e);
      }

      loading.value = false;
    }

    function deleteCheck(check) {
      $q.dialog({
        title: "Are you sure?",
        message: `Delete ${check.readable_desc}`,
        cancel: true,
        ok: { label: "Delete", color: "negative" },
        persistent: true,
      }).onOk(async () => {
        loading.value = true;
        try {
          const result = await removeCheck(check.id);
          await getChecks();
          notifySuccess(result);
        } catch (e) {
          console.error(e);
        }
        loading.value = false;
      });
    }

    async function resetCheckStatus(check) {
      // make sure there is a check result before sending
      if (!check.check_result.status) {
        notifyWarning("Check hasn't run yet");
      } else if (check.check_result.status === "passing") {
        notifyWarning("Check is already passing");
      }

      loading.value = true;
      try {
        const result = await resetCheck(check.check_result.id);
        await getChecks();
        notifySuccess(result);
        refreshDashboard(
          false /* clearTreeSelected */,
          false /* clearSubTable */,
        );
      } catch (e) {
        console.error(e);
      }
      loading.value = false;
    }

    function resetAllChecks() {
      $q.dialog({
        title: "Are you sure?",
        message: "Reset all checks status",
        cancel: true,
        ok: { label: "Reset", color: "negative" },
        persistent: true,
      }).onOk(async () => {
        loading.value = true;
        try {
          const result = await resetAllChecksStatus(selectedAgent.value);
          await getChecks();
          notifySuccess(result);
        } catch (e) {
          console.error(e);
        }
        loading.value = false;
      });
    }

    function showEventInfo(data) {
      $q.dialog({
        component: EventLogCheckOutput,
        componentProps: {
          evtLogData: data,
        },
      });
    }

    function showCheckGraphModal(check) {
      $q.dialog({
        component: CheckGraph,
        componentProps: {
          check: check,
        },
      });
    }

    function showScriptOutput(script) {
      $q.dialog({
        component: ScriptOutput,
        componentProps: {
          scriptInfo: script,
        },
      });
    }

    function showPingInfo(check) {
      $q.dialog({
        component: PreDialog,
        componentProps: {
          title: check.readable_desc,
          dialogStyle: "width: 50vw; max-width: 60vw",
          message: check.check_result.more_info,
        },
      });
    }

    function showCheckModal(type, check) {
      if (check && check.policy) return;

      let component;

      if (type === "diskspace") component = DiskSpaceCheck;
      else if (type === "memory") component = MemCheck;
      else if (type === "cpuload") component = CpuLoadCheck;
      else if (type === "hardware") component = HardwareCheck;
      else if (type === "ping") component = PingCheck;
      else if (type === "winsvc") component = WinSvcCheck;
      else if (type === "eventlog") component = EventLogCheck;
      else if (type === "script") component = ScriptCheck;
      else return;

      const componentProps = {
        check: check,
        parent: !check ? { agent: selectedAgent.value } : undefined,
        plat: type === "script" ? agentPlatform.value : undefined,
      };

      if (component === HardwareCheck) {
        openDialog(component, { componentProps, width: "680px" }).onOk(getChecks);
      } else {
        $q.dialog({ component, componentProps }).onOk(getChecks);
      }
    }

    watch(selectedAgent, (newValue) => {
      if (newValue) {
        getChecks();
      }
    });

    onMounted(() => {
      if (selectedAgent.value) getChecks();
    });

    return {
      // reactive data
      hardwareCheckStatus,
      checks,
      loading,
      pagination,
      tabHeight,
      selectedAgent,
      agentPlatform,
      dash_info_color,
      dash_positive_color,
      dash_warning_color,
      dash_negative_color,

      // non-reactive data
      columns,

      // methods
      getChecks,
      editCheck,
      deleteCheck,
      resetCheckStatus,
      truncateText,
      formatDate,
      getAlertSeverity,
      runChecks,
      resetAllChecks,
      grep,
      processOutput,

      // dialogs
      showScriptOutput,
      showCheckModal,
      showCheckGraphModal,
      showEventInfo,
      showPingInfo,
    };
  },
};
</script>
