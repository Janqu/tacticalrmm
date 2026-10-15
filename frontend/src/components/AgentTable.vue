<template>
  <div class="q-pa-none">
    <q-table
      dense
      :table-class="{
        'table-bgcolor': !$q.dark.isActive,
        'table-bgcolor-dark': $q.dark.isActive,
      }"
      v-model:pagination="pagination"
      class="agents-tbl-sticky qdt-agent-table"
      :table-style="{ 'max-height': tableHeight }"
      :rows="agents"
      :filter="search"
      :filter-method="filterTable"
      :columns="columns"
      :visible-columns="visibleColumns"
      row-key="agent_id"
      binary-state-sort
      virtual-scroll
      :rows-per-page-options="[0]"
      no-data-label="No Agents"
      :loading="agentTableLoading"
    >
      <!-- header slots -->
      <template #header-cell-smsalert="props">
        <q-th auto-width :props="props">
          <Tooltip :content="(sms_overdue_text)">
            <template #trigger>
            <Smartphone class="h-[1.5em] w-[1.5em]" />
            </template>
          </Tooltip>
        </q-th>
      </template>
      <template #header-cell-emailalert="props">
        <q-th auto-width :props="props">
          <Tooltip :content="(email_overdue_text)">
            <template #trigger>
            <Mail class="h-[1.5em] w-[1.5em]" />
            </template>
          </Tooltip>
        </q-th>
      </template>
      <template #header-cell-dashboardalert="props">
        <q-th auto-width :props="props">
          <Tooltip :content="(dashboard_overdue_text)">
            <template #trigger>
            <Bell class="h-[1.5em] w-[1.5em]" />
            </template>
          </Tooltip>
        </q-th>
      </template>
      <template #header-cell-plat="props">
        <q-th auto-width :props="props"></q-th>
      </template>
      <template #header-cell-mon-type="props">
        <q-th auto-width :props="props"></q-th>
      </template>
      <template #header-cell-checks-status="props">
        <q-th :props="props">
          <Tooltip :content="&quot;Checks Status&quot;">
            <template #trigger>
            <CheckCheck class="h-[1.2em] w-[1.2em]" />
            </template>
          </Tooltip>
        </q-th>
      </template>
      <template #header-cell-patchespending="props">
        <q-th auto-width :props="props">
          <Tooltip :content="&quot;Patches Pending&quot;">
            <template #trigger>
            <ShieldCheck class="h-[1.5em] w-[1.5em]" />
            </template>
          </Tooltip>
        </q-th>
      </template>
      <template #header-cell-pendingactions="props">
        <q-th auto-width :props="props">
          <Tooltip :content="&quot;Pending Actions&quot;">
            <template #trigger>
            <Clock class="h-[1.5em] w-[1.5em]" />
            </template>
          </Tooltip>
        </q-th>
      </template>
      <template #header-cell-agentstatus="props">
        <q-th auto-width :props="props">
          <Tooltip :content="&quot;Agent Status&quot;">
            <template #trigger>
            <Signal class="h-[1.2em] w-[1.2em]" />
            </template>
          </Tooltip>
        </q-th>
      </template>
      <template #header-cell-needs_reboot="props">
        <q-th auto-width :props="props">
          <Tooltip :content="&quot;Reboot&quot;">
            <template #trigger>
            <PowerOff class="h-[1.2em] w-[1.2em]" />
            </template>
          </Tooltip>
        </q-th>
      </template>
      <!-- body slots -->
      <template #body="props">
        <q-tr
          :key="props.row.agent_id"
          :props="props"
          :class="rowSelectedClass(props.row.agent_id)"
          @contextmenu="agentRowSelected(props.row.agent_id, props.row.plat)"
          @click="agentRowSelected(props.row.agent_id, props.row.plat)"
          @dblclick="rowDoubleClicked(props.row.agent_id, props.row.plat)"
        >
          <q-menu context-menu>
            <AgentActionMenu :agent="props.row" />
          </q-menu>
          <q-td>
            <q-checkbox
              v-if="
                props.row.alert_template &&
                props.row.alert_template.always_text !== null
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
              v-model="props.row.overdue_text_alert"
              dense
              @update:model-value="
                overdueAlert('text', props.row, props.row.overdue_text_alert)
              "
            >
              <q-tooltip>{{ sms_overdue_text }}</q-tooltip>
            </q-checkbox>
          </q-td>
          <q-td>
            <q-checkbox
              v-if="
                props.row.alert_template &&
                props.row.alert_template.always_email !== null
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
              v-model="props.row.overdue_email_alert"
              dense
              @update:model-value="
                overdueAlert('email', props.row, props.row.overdue_email_alert)
              "
            >
              <q-tooltip>{{ email_overdue_text }}</q-tooltip>
            </q-checkbox>
          </q-td>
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
              v-model="props.row.overdue_dashboard_alert"
              dense
              @update:model-value="
                overdueAlert(
                  'dashboard',
                  props.row,
                  props.row.overdue_dashboard_alert,
                )
              "
            >
              <q-tooltip>{{ dashboard_overdue_text }}</q-tooltip>
            </q-checkbox>
          </q-td>

          <q-td key="plat" :props="props">
            <Layers v-if="props.row.proxmox" class="h-4 w-4 text-orange-600" aria-label="Proxmox VE" />
            <Monitor class="h-4 w-4 text-primary" v-else-if="props.row.plat === 'windows'" />
            <Terminal class="h-4 w-4 text-primary" v-else-if="props.row.plat === 'linux'" />
            <Apple class="h-4 w-4 text-primary" v-else-if="props.row.plat === 'darwin'" />
            <Box class="h-4 w-4 text-primary" v-else-if="props.row.plat === 'freebsd'" />
          </q-td>

          <q-td key="mon-type" :props="props">
            <Server class="h-4 w-4 text-primary" v-if="props.row.monitoring_type === 'server'" />
            <Monitor class="h-4 w-4 text-primary" v-else  />
          </q-td>

          <q-td key="checks-status" :props="props">
            <Construction class="h-[1.2em] w-[1.2em]" v-if="props.row.maintenance_mode" />
            <CheckCheck class="h-[1.2em] w-[1.2em]" v-else-if="props.row.checks.failing > 0" />
            <CheckCheck class="h-[1.2em] w-[1.2em]" v-else-if="props.row.checks.warning > 0" />
            <CheckCheck class="h-[1.2em] w-[1.2em]" v-else-if="props.row.checks.info > 0" />
            <CheckCheck class="h-[1.2em] w-[1.2em]" v-else
               />
          </q-td>

          <q-td key="client_name" :props="props">{{
            props.row.client_name
          }}</q-td>
          <q-td key="site_name" :props="props">{{ props.row.site_name }}</q-td>
          <q-td key="hostname" :props="props">
            {{ props.row.hostname }}
            <button v-if="props.row.proxmox" type="button" class="ml-2 rounded border border-orange-500/40 px-2 py-0.5 text-xs text-orange-700 dark:text-orange-400 focus-visible:outline focus-visible:outline-2" :aria-expanded="props.expand" :aria-label="`Proxmox-Gäste von ${props.row.hostname} anzeigen`" @click.stop="props.expand = !props.expand" @dblclick.stop>
              Proxmox · {{ props.row.proxmox.vms }} VM · {{ props.row.proxmox.containers }} LXC {{ props.expand ? '▴' : '▾' }}
            </button>
          </q-td>
          <q-td key="description" :props="props">{{
            props.row.description
          }}</q-td>
          <q-td key="user" :props="props">
            <span v-if="props.row.italic" class="text-italic">{{
              props.row.logged_username
            }}</span>
            <span v-else>{{ props.row.logged_username }}</span>
          </q-td>
          <q-td key="patchespending" :props="props">
            <ShieldCheck class="h-[1.5em] w-[1.5em] text-primary" v-if="props.row.has_patches_pending" />
          </q-td>
          <q-td key="pendingactions" :props="props">
            <Clock class="h-[1.4em] w-[1.4em] cursor-pointer" v-if="props.row.pending_actions_count > 0" @click="showPendingActionsModal(props.row)" />
          </q-td>
          <!-- needs reboot -->
          <q-td key="needsreboot">
            <PowerOff class="text-primary" v-if="props.row.needs_reboot" />
          </q-td>
          <q-td key="agentstatus" class="text-center">
            <div
              v-if="props.row.status === 'overdue'"
              class="qdt-status-pill"
            >
              <span class="qdt-status-dot qdt-status-dot--overdue"></span>
              <Signal class="h-[1.1em] w-[1.1em] q-ml-xs" />
              <q-tooltip>Agent overdue</q-tooltip>
            </div>
            <div
              v-else-if="props.row.status === 'offline'"
              class="qdt-status-pill"
            >
              <span class="qdt-status-dot qdt-status-dot--offline"></span>
              <Signal class="h-[1.1em] w-[1.1em] q-ml-xs" />
              <q-tooltip>Agent offline</q-tooltip>
            </div>
            <div v-else class="qdt-status-pill">
              <span class="qdt-status-dot qdt-status-dot--online"></span>
              <Signal class="h-[1.1em] w-[1.1em] q-ml-xs" />
              <q-tooltip>Agent online</q-tooltip>
            </div>
          </q-td>
          <q-td key="last_seen" :props="props">{{
            formatDate(props.row.last_seen)
          }}</q-td>
          <q-td key="boot_time" :props="props">{{
            bootTime(props.row.boot_time)
          }}</q-td>
        </q-tr>
        <q-tr v-if="props.row.proxmox && props.expand" :key="`${props.row.agent_id}-proxmox`" class="q-virtual-scroll--with-prev">
          <q-td :colspan="props.cols.length" class="p-3">
            <ProxmoxOverview :info="props.row.proxmox" :host-status="props.row.status" />
          </q-td>
        </q-tr>
      </template>
    </q-table>
  </div>
</template>

<script>
import { notifyCreate } from "@/utils/notify";
import { useDashboardStore } from "@/stores/dashboard";
import mixins from "@/mixins/mixins";
import Tooltip from "@/components/ui/Tooltip.vue";
import { mapState as piniaMapState } from "pinia";
import { date } from "quasar";
import EditAgent from "@/components/modals/agents/EditAgent.vue";
import PendingActions from "@/components/logs/PendingActions.vue";
import ProxmoxOverview from "@/components/agents/ProxmoxOverview.vue";
import AgentActionMenu from "@/components/agents/AgentActionMenu.vue";
import { runURLAction } from "@/api/core";
import { runTakeControl, runRemoteBackground } from "@/api/agents";
import { capitalize } from "vue";
import { useClientsStore, useAgentsStore, useConfigStore } from "@/stores";
import { Layers, Smartphone, Mail, Bell, CheckCheck, ShieldCheck, Clock, Signal, PowerOff, Monitor, Terminal, Apple, Box, Server, Construction } from "lucide-vue-next";

export default {
  name: "AgentTable",
  components: {
    Layers, ProxmoxOverview,














    Construction,













    Server,












    Box,











    Apple,










    Terminal,









    Monitor,








    PowerOff,







    Signal,






    Clock,





    ShieldCheck,




    CheckCheck,



    Bell,


    Mail,

    Smartphone,
    AgentActionMenu,
  
    Tooltip,},
  mixins: [mixins],
  inject: ["refreshDashboard"],
  props: ["agents", "columns", "search", "visibleColumns"],
  data() {
    return {
      pagination: {
        rowsPerPage: 0,
        sortBy: "hostname",
        descending: false,
      },
      dashboard_overdue_text: "Show a dashboard alert when agent is overdue",
      email_overdue_text: "Send an email alert when agent is overdue",
      sms_overdue_text: "Send a SMS alert when agent is overdue",
    };
  },
  methods: {
    filterTable(rows, terms, cols, cellValue) {
      const hiddenFields = [
        "version",
        "operating_system",
        "public_ip",
        "cpu_model",
        "graphics",
        "local_ips",
        "make_model",
        "physical_disks",
        "custom_fields",
        "serial_number",
      ];
      // quasar filter only does visible columns so this is a hack to add hidden columns we want to filter
      // originally I was modifying cols directly but this led to phantom colum so doing it this way now
      // https://github.com/amidaware/tacticalrmm/issues/1264
      const allColumns = [...cols, ...hiddenFields.map((field) => ({ field }))];

      const lowerTerms = terms ? terms.toLowerCase() : "";
      let advancedFilter = false;
      let availability = null;
      let checks = false;
      let patches = false;
      let actions = false;
      let reboot = false;
      let search = "";

      const params = lowerTerms.trim().split(" ");
      // parse search text and set variables
      params.forEach((param) => {
        if (param.includes("is:")) {
          advancedFilter = true;
          let filter = param.split(":")[1];
          if (filter === "patchespending") patches = true;
          if (filter === "actionspending") actions = true;
          else if (filter === "checksfailing") checks = true;
          else if (filter === "rebootneeded") reboot = true;
          else if (
            filter === "online" ||
            filter === "offline" ||
            filter === "expired" ||
            filter === "overdue"
          )
            availability = filter;
        } else {
          search = param + "";
        }
      });

      return rows.filter((row) => {
        if (advancedFilter) {
          if (checks && !row.checks.has_failing_checks) return false;
          if (patches && !row.has_patches_pending) return false;
          if (actions && row.pending_actions_count === 0) return false;
          if (reboot && !row.needs_reboot) return false;
          if (availability === "online" && row.status !== "online")
            return false;
          else if (availability === "offline" && row.status !== "offline")
            return false;
          else if (availability === "overdue" && row.status !== "overdue")
            return false;
          else if (availability === "expired") {
            let now = new Date();
            let last_seen = new Date(row.last_seen);
            let diff = date.getDateDiff(now, last_seen, "days");
            if (diff < 30) return false;
          }
        }

        if (row.proxmox) {
          const guests = row.proxmox.guests.map((guest) => `${guest.type === "qemu" ? "VM" : "LXC"} ${guest.vmid} ${guest.name}`).join(" ");
          if (`Proxmox ${row.proxmox.node} ${guests}`.toLowerCase().includes(search)) return true;
        }
        // Normal text filter
        return allColumns.some((col) => {
          let valObj = cellValue(col, row);
          if (Array.isArray(valObj)) {
            valObj = valObj.map((item) => (item.value ? item.value : item));
          }
          const val = valObj + "";
          const haystack =
            val === "undefined" || val === "null" ? "" : val.toLowerCase();
          return haystack.indexOf(search) !== -1;
        });
      });
    },
    rowDoubleClicked(agent_id, agentPlatform) {
      useClientsStore().setActiveRow(agent_id);
      this.$q.loading.show();
      // give time for store to change active row
      setTimeout(() => {
        this.$q.loading.hide();
        switch (this.agentDblClickAction) {
          case "editagent":
            this.showEditAgent(agent_id);
            break;
          case "takecontrol":
            runTakeControl(agent_id);
            break;
          case "remotebg":
            runRemoteBackground(agent_id, agentPlatform);
            break;
          case "urlaction":
            runURLAction({ agent_id: agent_id, action: this.agentUrlAction });
            break;
        }
      }, 500);
    },
    showPendingActionsModal(agent) {
      this.$q.dialog({
        component: PendingActions,
        componentProps: {
          agent: agent,
        },
      });
    },
    agentRowSelected(agent_id, agentPlatform) {
      useClientsStore().setActiveRow(agent_id);
      useAgentsStore().setAgentPlatform(agentPlatform);
    },
    overdueAlert(category, agent, alert_action) {
      let db_field = "";
      if (category === "email") db_field = "overdue_email_alert";
      else if (category === "text") db_field = "overdue_text_alert";
      else if (category === "dashboard") db_field = "overdue_dashboard_alert";

      const action = !alert_action ? "enabled" : "disabled";
      const data = {
        [db_field]: !alert_action,
      };
      const alertColor = !alert_action
        ? this.dash_positive_color
        : this.dash_info_color;
      this.$axios.put(`/agents/${agent.agent_id}/`, data).then(() => {
        notifyCreate({
          color: alertColor,
          textColor: "black",
          icon: "fas fa-check-circle",
          message: `${capitalize(category)} alerts will now be ${action} when ${
            agent.hostname
          } is overdue.`,
          timeout: 5000,
        });
      });
    },
    agentClass(status) {
      if (status === "offline") {
        return "agent-offline";
      } else if (status === "overdue") {
        return "agent-overdue";
      } else {
        return "agent-normal";
      }
    },
    rowSelectedClass(agent_id) {
      if (agent_id === this.selectedRow) {
        return this.$q.dark.isActive ? "highlight-dark" : "highlight";
      } else {
        return "";
      }
    },
    showEditAgent(agent_id) {
      this.$q
        .dialog({
          component: EditAgent,
          componentProps: {
            agent_id: agent_id,
          },
        })
        .onOk(() => {
          this.refreshDashboard();
          useAgentsStore().refreshSummaryTab = true;
        });
    },
  },
  computed: {
    ...piniaMapState(useDashboardStore, ["tableHeight", "dashInfoColor", "dashPositiveColor", "dashNegativeColor", "dashWarningColor"]),
    agentDblClickAction() {
      return useAgentsStore().agentDblClickAction;
    },
    agentUrlAction() {
      return useAgentsStore().agentUrlAction;
    },
    selectedRow() {
      return useClientsStore().selectedRow;
    },
    agentTableLoading() {
      return useAgentsStore().agentTableLoading;
    },
    formatDate() {
      return useConfigStore().formatDate;
    },
  },
};
</script>

<style scoped>
.qdt-agent-table :deep(.q-table__container) {
  border-radius: 0;
}

.qdt-agent-table :deep(.q-table th) {
  font-weight: 600;
  font-size: 0.8rem;
  text-transform: uppercase;
  letter-spacing: 0.04em;
}

.qdt-agent-table :deep(.q-table td) {
  padding-top: 6px;
  padding-bottom: 6px;
}

.qdt-status-pill {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 4px;
  padding: 2px 8px;
  border-radius: 999px;
  background: rgba(0, 0, 0, 0.03);
}

body.body--dark .qdt-status-pill {
  background: rgba(255, 255, 255, 0.05);
}
</style>
