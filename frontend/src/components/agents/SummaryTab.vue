<template>
  <div v-if="!selectedAgent" class="p-2">No agent selected</div>
  <div v-else-if="!summary && loading" class="p-4 flex flex-center">
    <q-circular-progress
      indeterminate
      size="50px"
      color="primary"
      class="m-4"
    />
  </div>
  <div v-else-if="summary" class="qdt-summary">
                           
    <div class="qdt-summary-header">
      <div class="qdt-summary-title">
        <UiButton variant="ghost" size="icon" aria-label="refresh" class="mr-2" @click="refreshSummary"><RefreshCw class="h-4 w-4" /></UiButton>
        <div
          v-if="summary.status === 'overdue'"
          class="qdt-status-pill qdt-status-pill--overdue mr-2"
        >
          <span class="qdt-status-dot qdt-status-dot--overdue"></span>
          <span>Overdue</span>
        </div>
        <div
          v-else-if="summary.status === 'offline'"
          class="qdt-status-pill qdt-status-pill--offline mr-2"
        >
          <span class="qdt-status-dot qdt-status-dot--offline"></span>
          <span>Offline</span>
        </div>
        <div v-else class="qdt-status-pill qdt-status-pill--online mr-2">
          <span class="qdt-status-dot qdt-status-dot--online"></span>
          <span>Online</span>
        </div>
        <div class="text-h6 text-weight-medium">{{ summary.hostname }}</div>
        <span v-if="summary.proxmox" class="ml-2 rounded border border-orange-500/40 px-2 py-1 text-xs text-orange-700 dark:text-orange-400">Proxmox VE</span>
        <q-badge
          v-if="summary.maintenance_mode"
          color="positive"
          class="ml-2"
        >
          Maintenance Mode
        </q-badge>
        <div class="text-caption text-grey ml-2">
          {{ summary.operating_system }} &middot; Agent v{{ summary.version }}
          <q-badge
            v-if="desktopBackendHint"
            :color="desktopIssueIsWarning ? 'warning' : 'grey-6'"
            class="ml-2"
          >
            {{ desktopBackendHint }}
            <q-tooltip v-if="desktopIssue">{{ desktopIssue }}</q-tooltip>
          </q-badge>
        </div>
      </div>
      <div class="qdt-summary-actions">
        <UiButton variant="ghost" size="sm" class="mr-2" @click="openAgentWindow(selectedAgent)"><ExternalLink class="h-4 w-4" />Popout</UiButton>
        <UiButton variant="ghost" size="sm" class="mr-2" @click="runTakeControl(selectedAgent)"><Monitor class="h-4 w-4" />Take Control</UiButton>
        <q-btn-dropdown dense flat size="sm" no-caps label="Actions">
          <AgentActionMenu :agent="summary" />
        </q-btn-dropdown>
      </div>
    </div>

                       
    <div class="row gap-4 mt-1">
      <div class="col-12 col-md-4">
        <Card class="qdt-card qdt-summary-card">
          <CardHeader class="qdt-summary-card__header">
            <Monitor class="h-3 w-3 mr-2 text-primary" />
            <span class="text-weight-medium">Hardware Details</span>
          </CardHeader>
          <Separator />
          <CardFooter class="p-0">
            <q-list dense class="qdt-summary-list">
              <q-item>
                <q-item-section avatar>
                  <Monitor class="h-3 w-3" />
                </q-item-section>
                <q-item-section>
                  <q-item-label caption>Model</q-item-label>
                  <q-item-label>{{ summary.make_model }}</q-item-label>
                </q-item-section>
              </q-item>
              <q-item>
                <q-item-section avatar>
                  <Cpu class="h-3 w-3" />
                </q-item-section>
                <q-item-section>
                  <q-item-label caption>CPU</q-item-label>
                  <q-item-label>{{ cpu }}</q-item-label>
                </q-item-section>
              </q-item>
              <q-item>
                <q-item-section avatar>
                  <MemoryStick class="h-3 w-3" />
                </q-item-section>
                <q-item-section>
                  <q-item-label caption>Memory</q-item-label>
                  <q-item-label>{{ summary.total_ram }} GB RAM</q-item-label>
                </q-item-section>
              </q-item>
              <q-item v-for="(disk, i) in summary.physical_disks" :key="disk + i">
                <q-item-section avatar>
                  <HardDrive class="h-3 w-3" />
                </q-item-section>
                <q-item-section>
                  <q-item-label caption>Physical Disk {{ i + 1 }}</q-item-label>
                  <q-item-label>{{ disk }}</q-item-label>
                </q-item-section>
              </q-item>
              <q-item>
                <q-item-section avatar>
                  <Tv class="h-3 w-3" />
                </q-item-section>
                <q-item-section>
                  <q-item-label caption>Graphics</q-item-label>
                  <q-item-label>{{ summary.graphics }}</q-item-label>
                </q-item-section>
              </q-item>
              <q-item v-if="serial_number">
                <q-item-section avatar>
                  <Barcode class="h-3 w-3" />
                </q-item-section>
                <q-item-section>
                  <q-item-label caption>Serial Number</q-item-label>
                  <q-item-label>{{ serial_number }}</q-item-label>
                </q-item-section>
              </q-item>
              <q-item>
                <q-item-section avatar>
                  <Globe class="h-3 w-3" />
                </q-item-section>
                <q-item-section>
                  <q-item-label caption>Public IP</q-item-label>
                  <q-item-label>{{ summary.public_ip }}</q-item-label>
                </q-item-section>
              </q-item>
              <q-item>
                <q-item-section avatar>
                  <Network class="h-3 w-3" />
                </q-item-section>
                <q-item-section>
                  <q-item-label caption>LAN IP</q-item-label>
                  <q-item-label>{{ summary.local_ips }}</q-item-label>
                </q-item-section>
              </q-item>
            </q-list>
          </CardFooter>
        </Card>

        <Card v-if="customFields.length > 0" class="qdt-card qdt-summary-card mt-4">
          <CardHeader class="qdt-summary-card__header">
            <User class="h-3 w-3 mr-2 text-primary" />
            <span class="text-weight-medium">Custom Fields</span>
          </CardHeader>
          <Separator />
          <CardFooter class="p-0">
            <q-list dense class="qdt-summary-list">
              <q-item v-for="(field, i) in customFields" :key="field + i">
                <q-item-section>
                  <q-item-label caption>{{ field.name }}</q-item-label>
                  <q-item-label>{{ field.value }}</q-item-label>
                </q-item-section>
              </q-item>
            </q-list>
          </CardFooter>
        </Card>
      </div>

      <div class="col-12 col-md-3">
        <Card class="qdt-card qdt-summary-card">
          <CardHeader class="qdt-summary-card__header">
            <CheckCheck class="h-3 w-3 mr-2 text-primary" />
            <span class="text-weight-medium">Checks Status</span>
          </CardHeader>
          <Separator />
          <CardFooter>
            <div v-if="summary.checks.total !== 0" class="gap-2">
              <div
                v-if="summary.checks.passing"
                class="qdt-check-badge qdt-check-badge--passing"
              >
                <Check class="h-3 w-3" />
                <span>{{ summary.checks.passing }} passing</span>
              </div>
              <div
                v-if="summary.checks.failing"
                class="qdt-check-badge qdt-check-badge--failing"
              >
                <XCircle class="h-3 w-3" />
                <span>{{ summary.checks.failing }} failing</span>
              </div>
              <div
                v-if="summary.checks.warning"
                class="qdt-check-badge qdt-check-badge--warning"
              >
                <AlertTriangle class="h-3 w-3" />
                <span>{{ summary.checks.warning }} warning</span>
              </div>
              <div
                v-if="summary.checks.info"
                class="qdt-check-badge qdt-check-badge--info"
              >
                <Info class="h-3 w-3" />
                <span>{{ summary.checks.info }} info</span>
              </div>
              <div
                v-if="
                  summary.checks.total !== 0 &&
                  summary.checks.passing === 0 &&
                  summary.checks.failing === 0 &&
                  summary.checks.warning === 0 &&
                  summary.checks.info === 0
                "
                class="text-caption text-grey"
              >
                {{ summary.checks.total }} checks awaiting first synchronization
              </div>
            </div>
            <div v-else class="text-grey">No checks configured</div>
          </CardFooter>
        </Card>
      </div>

      <div class="col-12 col-md-5">
        <Card class="qdt-card qdt-summary-card">
          <CardHeader class="qdt-summary-card__header">
            <HardDrive class="h-3 w-3 mr-2 text-primary" />
            <span class="text-weight-medium">Disks</span>
          </CardHeader>
          <Separator />
          <CardFooter>
            <div
              v-for="disk in disks"
              :key="disk.device"
              class="qdt-disk-row mb-4"
            >
              <div class="row items-center justify-between mb-1">
                <span class="text-weight-medium">{{ disk.device }}</span>
                <span class="text-caption text-grey">{{ disk.fstype }}</span>
              </div>
              <q-linear-progress
                rounded
                size="18px"
                :value="disk.percent / 100"
                :color="diskBarColor(disk.percent)"
                class="mb-1"
              />
              <div class="row justify-between text-caption">
                <span>{{ disk.percent }}% used</span>
                <span>{{ disk.free }} free of {{ disk.total }}</span>
              </div>
            </div>
          </CardFooter>
        </Card>
      </div>
    </div>
    <ProxmoxOverview v-if="summary.proxmox" :info="summary.proxmox" :host-status="summary.status" class="mt-4" />
    <q-inner-loading :showing="loading" color="primary" />
  </div>
</template>

<script>
// composition imports
import { ref, computed, watch, onMounted } from "vue";
import {
  fetchAgent,
  refreshAgentWMI,
  runTakeControl,
  openAgentWindow,
} from "@/api/agents";
import ProxmoxOverview from "@/components/agents/ProxmoxOverview.vue";
import { notifySuccess } from "@/utils/notify";
import { fetchCustomFields } from "@/api/core";

// ui imports
import AgentActionMenu from "@/components/agents/AgentActionMenu.vue";
import { useClientsStore, useAgentsStore, useDashboardStore } from "@/stores";
import Separator from "@/components/ui/Separator.vue";
import Card from "@/components/ui/Card.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import { Monitor, Cpu, MemoryStick, HardDrive, Tv, Barcode, Globe, Network, User, CheckCheck, Check, XCircle, AlertTriangle, Info } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

export default {
  name: "SummaryTab",
  components: {
    ProxmoxOverview,


















    UiButton,

















    Info,
















    AlertTriangle,















    XCircle,














    Check,













    CheckCheck,












    User,











    Network,










    Globe,









    Barcode,








    Tv,







    HardDrive,






    MemoryStick,





    Cpu,




    Monitor,



    CardHeader, CardFooter,


    Card,

    Separator,
    AgentActionMenu,
  },
  setup() {
    // vuex setup
    const selectedAgent = computed(() => useClientsStore().selectedRow);
    const refreshSummaryTab = computed(() => useAgentsStore().refreshSummaryTab);
    const dash_info_color = computed(() => useDashboardStore().dashInfoColor);
    const dash_positive_color = computed(() => useDashboardStore().dashPositiveColor);
    const dash_negative_color = computed(() => useDashboardStore().dashNegativeColor);
    const dash_warning_color = computed(() => useDashboardStore().dashWarningColor);

    // summary tab logic
    const summary = ref(null);
    const customFieldsDefinitions = ref(null);
    const loading = ref(false);

    const serial_number = computed(() => {
      if (summary.value.plat === "windows") {
        return summary.value.wmi_detail.bios?.[0]?.[0]?.SerialNumber;
      } else {
        return summary.value.wmi_detail.serialnumber;
      }
    });

    const cpu = computed(() => {
      if (summary.value.cpu_model?.length > 1) {
        return `${summary.value.cpu_model.length}x ${summary.value.cpu_model[0]}`;
      }
      return summary.value.cpu_model[0];
    });

    function diskBarColor(percent) {
      if (percent < 80) {
        return dash_positive_color.value;
      } else if (percent >= 80 && percent < 95) {
        return dash_warning_color.value;
      } else {
        return dash_negative_color.value;
      }
    }

    const disks = computed(() => {
      if (!summary.value.disks) {
        return [];
      }

      const entries = Object.entries(summary.value.disks);
      const ret = [];
      // eslint-disable-next-line @typescript-eslint/no-unused-vars
      for (let [k, v] of entries) {
        ret.push(v);
      }
      return ret;
    });

    const customFields = computed(() => {
      if (!summary.value.custom_fields) {
        return [];
      }
      if (!customFieldsDefinitions.value) {
        return [];
      }
      const ret = [];
      for (const customField of summary.value.custom_fields) {
        const definition = customFieldsDefinitions.value.find(
          (def) => def.id === customField.field,
        );
        if (
          definition &&
          !definition.hide_in_summary &&
          customField.value?.length > 0
        ) {
          ret.push({
            name: definition.name,
            value: customField.value,
          });
        }
      }

      return ret;
    });

    const desktopBackendLabels = {
      wayland_attach: "Wayland-Sitzung (echter Bildschirm)",
      x11_private: "Privater X11-Desktop",
      windows_session: "Windows-Sitzung",
      none: "Nicht verfügbar",
    };

    const desktopBackendHint = computed(() => {
      const backend = summary.value?.remote_control?.desktop_backend;
      return desktopBackendLabels[backend] || "";
    });

    const desktopIssue = computed(
      () => summary.value?.remote_control?.desktop_issue || "",
    );

    const desktopIssueIsWarning = computed(() => {
      const backend = summary.value?.remote_control?.desktop_backend;
      return backend === "x11_private" || backend === "none";
    });

    async function getSummary() {
      loading.value = true;
      summary.value = await fetchAgent(selectedAgent.value);
      customFieldsDefinitions.value = await fetchCustomFields();
      useAgentsStore().refreshSummaryTab = false;
      useAgentsStore().setAgentPlatform(summary.value.plat);
      loading.value = false;
    }

    async function refreshSummary() {
      loading.value = true;
      summary.value = await fetchAgent(selectedAgent.value);
      try {
        const result = await refreshAgentWMI(selectedAgent.value);
        await getSummary();
        notifySuccess(result);
      } catch (e) {
        console.error(e);
      }
      loading.value = false;
    }

    watch(selectedAgent, (newValue) => {
      if (newValue) {
        getSummary();
      }
    });

    watch(refreshSummaryTab, (newValue) => {
      if (newValue && selectedAgent.value) {
        getSummary();
      }

      useAgentsStore().refreshSummaryTab = false;
    });

    onMounted(() => {
      if (selectedAgent.value) getSummary();
    });

    return {
      // reactive data
      summary,
      customFields,
      loading,
      selectedAgent,
      disks,
      dash_info_color,
      dash_positive_color,
      dash_warning_color,
      dash_negative_color,
      serial_number,
      cpu,
      desktopBackendHint,
      desktopIssue,
      desktopIssueIsWarning,

      // methods
      getSummary,
      refreshSummary,
      diskBarColor,
      runTakeControl,
      openAgentWindow,
    };
  },
};
</script>

<style scoped>
.qdt-summary {
  padding: 0.75rem;
}

.qdt-summary-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 0.75rem;
  margin-bottom: 0.5rem;
}

.qdt-summary-title {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 0.25rem;
}

.qdt-summary-actions {
  display: flex;
  align-items: center;
}

.qdt-status-pill {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 2px 10px;
  border-radius: 999px;
  font-size: 0.8rem;
  font-weight: 500;
}

.qdt-status-pill--online {
  background: rgba($qdt-status-online, 0.12);
  color: $qdt-status-online;
}

.qdt-status-pill--offline {
  background: rgba($qdt-status-offline, 0.12);
  color: $qdt-status-offline;
}

.qdt-status-pill--overdue {
  background: rgba($qdt-status-overdue, 0.12);
  color: $qdt-status-overdue;
}

.qdt-summary-card {
  height: 100%;
}

.qdt-summary-card__header {
  display: flex;
  align-items: center;
  padding: 0.75rem 1rem;
  min-height: 48px;
}

.qdt-summary-list .q-item {
  min-height: 44px;
  padding-left: 1rem;
  padding-right: 1rem;
}

.qdt-summary-list .q-item__section--avatar {
  min-width: 28px;
}

.qdt-check-badge {
  display: inline-flex;
  align-items: center;
  gap: 0.5rem;
  padding: 0.4rem 0.75rem;
  border-radius: 8px;
  font-size: 0.9rem;
  font-weight: 500;
}

.qdt-check-badge--passing {
  background: rgba($qdt-status-online, 0.12);
  color: $qdt-status-online;
}

.qdt-check-badge--failing {
  background: rgba($qdt-status-offline, 0.12);
  color: $qdt-status-offline;
}

.qdt-check-badge--warning {
  background: rgba($qdt-status-warning, 0.12);
  color: $qdt-status-warning;
}

.qdt-check-badge--info {
  background: rgba($qdt-status-info, 0.12);
  color: $qdt-status-info;
}

.qdt-disk-row {
  padding: 0.5rem 0;
  border-bottom: 1px solid $qdt-border-light;
}

.qdt-disk-row:last-child {
  border-bottom: none;
}

body.body--dark .qdt-disk-row {
  border-color: $qdt-border-dark;
}
</style>
