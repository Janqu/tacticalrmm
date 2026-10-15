<template>
  <div class="row">
    <div class="col-12">
      <UiButton variant="ghost" size="icon" aria-label="refresh" v-if="!!selectedPolicy" class="q-mr-sm" @click="getChecks"><RefreshCw class="h-4 w-4" /></UiButton>
      <q-btn-dropdown
        v-if="!!selectedPolicy"
        icon="add"
        label="New"
        no-caps
        dense
        flat
      >
        <q-list dense style="min-width: 200px">
          <q-item clickable v-close-popup @click="showCheckModal('hardware')">
            <q-item-section side><HardDrive class="h-3 w-3" /></q-item-section>
            <q-item-section>Hardware-Zustand</q-item-section>
          </q-item>
          <q-item clickable v-close-popup @click="showCheckModal('diskspace')">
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
          <q-item clickable v-close-popup @click="showCheckModal('cpuload')">
            <q-item-section side>
              <Cpu class="h-3 w-3" />
            </q-item-section>
            <q-item-section>CPU Load Check</q-item-section>
          </q-item>
          <q-item clickable v-close-popup @click="showCheckModal('memory')">
            <q-item-section side>
              <MemoryStick class="h-3 w-3" />
            </q-item-section>
            <q-item-section>Memory Check</q-item-section>
          </q-item>
          <q-item clickable v-close-popup @click="showCheckModal('winsvc')">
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
          <q-item clickable v-close-popup @click="showCheckModal('eventlog')">
            <q-item-section side>
              <ClipboardList class="h-3 w-3" />
            </q-item-section>
            <q-item-section>Event Log Check</q-item-section>
          </q-item>
        </q-list>
      </q-btn-dropdown>

      <q-table
        :table-class="{
          'table-bgcolor': !$q.dark.isActive,
          'table-bgcolor-dark': $q.dark.isActive,
        }"
        class="tabs-tbl-sticky"
        :rows="checks"
        :columns="columns"
        v-model:pagination="pagination"
        :rows-per-page-options="[0]"
        row-key="id"
        binary-state-sort
        dense
        hide-pagination
        virtual-scroll
      >
        <!-- No data Slot -->
        <template v-slot:no-data>
          <div class="full-width row flex-center q-gutter-sm">
            <span v-if="!selectedPolicy"
              >Click on a policy to see the checks</span
            >
            <span v-else>There are no checks added to this policy</span>
          </div>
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
                >
                  <q-item-section side>
                    <Pencil />
                  </q-item-section>
                  <q-item-section>Edit</q-item-section>
                </q-item>
                <q-item clickable v-close-popup @click="deleteCheck(props.row)">
                  <q-item-section side>
                    <Trash2 />
                  </q-item-section>
                  <q-item-section>Delete</q-item-section>
                </q-item>

                <q-separator></q-separator>

                <q-item
                  clickable
                  v-close-popup
                  @click="showPolicyStatus(props.row)"
                >
                  <q-item-section side>
                    <RefreshCw />
                  </q-item-section>
                  <q-item-section>Policy Status</q-item-section>
                </q-item>

                <q-separator></q-separator>

                <q-item clickable v-close-popup>
                  <q-item-section>Close</q-item-section>
                </q-item>
              </q-list>
            </q-menu>
            <!-- tds -->
            <q-td>
              <q-checkbox
                dense
                @update:model-value="
                  checkAlert(props.row.id, 'Text', props.row.text_alert)
                "
                v-model="props.row.text_alert"
              />
            </q-td>
            <q-td>
              <q-checkbox
                dense
                @update:model-value="
                  checkAlert(props.row.id, 'Email', props.row.email_alert)
                "
                v-model="props.row.email_alert"
              />
            </q-td>
            <q-td>
              <q-checkbox
                dense
                @update:model-value="
                  checkAlert(
                    props.row.id,
                    'Dashboard',
                    props.row.dashboard_alert
                  )
                "
                v-model="props.row.dashboard_alert"
              />
            </q-td>
            <q-td>{{ props.row.readable_desc }}</q-td>
            <q-td>
              <span
                style="cursor: pointer; text-decoration: underline"
                @click="showPolicyStatus(props.row)"
                class="status-cell text-primary"
                >See Status</span
              >
            </q-td>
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
  </div>
</template>

<script>
import { useDashboardStore } from "@/stores/dashboard";
import { mapState as piniaMapState } from "pinia";
import Tooltip from "@/components/ui/Tooltip.vue";
import mixins from "@/mixins/mixins";
import PolicyStatus from "@/components/automation/modals/PolicyStatus.vue";
import DiskSpaceCheck from "@/components/checks/DiskSpaceCheck.vue";
import PingCheck from "@/components/checks/PingCheck.vue";
import CpuLoadCheck from "@/components/checks/CpuLoadCheck.vue";
import HardwareCheck from "@/components/checks/HardwareCheck.vue";
import MemCheck from "@/components/checks/MemCheck.vue";
import WinSvcCheck from "@/components/checks/WinSvcCheck.vue";
import ScriptCheck from "@/components/checks/ScriptCheck.vue";
import EventLogCheck from "@/components/checks/EventLogCheck.vue";
import { HardDrive, Network, Cpu, MemoryStick, Settings, Terminal, ClipboardList, Smartphone, Mail, Bell, Pencil, Trash2, RefreshCw } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

export default {
  components: {













 UiButton,












 RefreshCw,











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
  name: "PolicyChecksTab",
  mixins: [mixins],
  props: {
    selectedPolicy: !Number,
  },
  data() {
    return {
      checks: [],
      columns: [
        { name: "smsalert", field: "text_alert", align: "left" },
        { name: "emailalert", field: "email_alert", align: "left" },
        { name: "dashboardalert", field: "dashboard_alert", align: "left" },
        {
          name: "desc",
          field: "readable_desc",
          label: "Description",
          align: "left",
          sortable: true,
        },
        { name: "status", label: "Status", field: "status", align: "left" },
        {
          name: "assigned_task",
          label: "Assigned Tasks",
          field: "assigned_task",
          align: "left",
          sortable: true,
        },
      ],
      pagination: {
        rowsPerPage: 0,
        sortBy: "status",
        descending: true,
      },
    };
  },
  watch: {
    selectedPolicy: function (newValue, oldValue) {
      if (newValue !== oldValue) this.getChecks();
    },
  },
  computed: {
    ...piniaMapState(useDashboardStore, ["dashPositiveColor", "dashWarningColor"]),
  },
  methods: {
    getChecks() {
      this.$q.loading.show();
      this.$axios
        .get(`/automation/policies/${this.selectedPolicy}/checks/`)
        .then((r) => {
          this.checks = r.data;
          this.$q.loading.hide();
        })
        .catch(() => {
          this.$q.loading.hide();
        });
    },
    checkAlert(id, alert_type, action) {
      this.$q.loading.show();
      const data = {};

      if (alert_type === "Email") {
        data.email_alert = !action;
      } else if (alert_type === "Text") {
        data.text_alert = !action;
      } else {
        data.dashboard_alert = !action;
      }

      data.check_alert = true;
      const act = !action ? "enabled" : "disabled";
      const color = !action
        ? this.dash_positive_color
        : this.dash_warning_color;
      this.$axios
        .put(`/checks/${id}/`, data)
        .then(() => {
          this.$q.loading.hide();
          this.$q.notify({
            color: color,
            icon: "fas fa-check-circle",
            message: `${alert_type} alerts ${act}`,
          });
        })
        .catch(() => {
          this.$q.loading.hide();
        });
    },
    deleteCheck(check) {
      this.$q
        .dialog({
          title: `Delete ${check.check_type} check?`,
          ok: { label: "Delete", color: "negative" },
          cancel: true,
        })
        .onOk(() => {
          this.$q.loading.show();
          this.$axios
            .delete(`/checks/${check.id}/`)
            .then(() => {
              this.getChecks();
              this.$q.loading.hide();
              this.notifySuccess("Check Deleted!");
            })
            .catch(() => {
              this.$q.loading.hide();
            });
        });
    },
    showPolicyStatus(check) {
      this.$q.dialog({
        component: PolicyStatus,
        componentProps: {
          type: "check",
          item: check,
        },
      });
    },
    showCheckModal(type, check) {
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

      this.$q
        .dialog({
          component: component,
          componentProps: {
            check: check,
            parent: !check ? { policy: this.selectedPolicy } : undefined,
          },
        })
        .onOk(this.getChecks);
    },
  },
  created() {
    this.getChecks();
  },
};
</script>
