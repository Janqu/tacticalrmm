<template>
  <q-dialog ref="dialog" @hide="onHide">
    <Card class="q-dialog-plugin" style="min-width: 70vw">
      <q-bar class="bg-transparent text-foreground">
        <UiButton
          ref="refresh"
          variant="ghost"
          size="icon"
          aria-label="Refresh"
          class="q-mr-sm"
          @click="refresh"
        >
          <RefreshCw class="h-4 w-4" />
        </UiButton>
        <span class="text-base font-semibold tracking-tight">
          {{ title.slice(0, 27) }}
        </span>
        <q-space />
        <UiButton variant="ghost" size="icon" aria-label="Close" v-close-popup>
          <X class="h-4 w-4" />
        </UiButton>
      </q-bar>
      <q-separator />
      <CardContent>
        <q-table
          style="max-height: 35vh"
          :table-class="{
            'table-bgcolor': !$q.dark.isActive,
            'table-bgcolor-dark': $q.dark.isActive,
          }"
          class="tabs-tbl-sticky"
          :rows="data"
          :columns="columns"
          v-model:pagination="pagination"
          :rows-per-page-options="[0]"
          row-key="id"
          binary-state-sort
          dense
          virtual-scroll
          hide-pagination
          no-data-label="There are no agents in this policy"
        >
            <!-- header slots -->         <template v-slot:header-cell-statusicon="props">
            <q-th auto-width :props="props"></q-th>
          </template>
            <!-- body slots -->         <template v-slot:body="props">
            <q-tr :props="props">
                <!-- tds -->               <!-- agent hostname -->             <q-td>{{ props.row.hostname }}</q-td>
                <!-- status icon -->             <q-td v-if="props.row.status === 'passing'">
                <Tooltip :content="&quot;Passing&quot;">
                  <template #trigger>
                  <CheckCircle2 style="font-size: 1.3rem" />
                  </template>
                </Tooltip>
              </q-td>
              <q-td v-else-if="props.row.status === 'failing'">
                <Info v-if="props.row.alert_severity === 'info'" style="font-size: 1.3rem" />
                <AlertTriangle v-else-if="props.row.alert_severity === 'warning'" style="font-size: 1.3rem" />
                <AlertOctagon v-else
                   style="font-size: 1.3rem" />
              </q-td>
              <q-td v-else></q-td>
                <!-- status text -->
              <q-td v-if="props.row.sync_status === 'syncing'">Synchronization in progress</q-td>
              <q-td v-else-if="props.row.sync_status === 'syncuncertain'">Synchronization outcome unknown — check agent before retrying</q-td>
              <q-td v-else-if="props.row.status === 'pending'"
                >Awaiting First Synchronization</q-td
              >
              <q-td v-else-if="props.row.sync_status === 'notsynced'"
                >Will sync on next agent checkin</q-td
              >
              <q-td v-else-if="props.row.sync_status === 'synced'"
                >Synced with agent</q-td
              >
              <q-td v-else-if="props.row.sync_status === 'pendingdeletion'"
                >Pending deletion on agent</q-td
              >
              <q-td v-else-if="props.row.sync_status === 'initial'"
                >Waiting for task creation on agent</q-td
              >
              <q-td v-else></q-td>
                <!-- more info -->             <q-td v-if="props.row.check_type === 'ping'">
                <span
                  style="cursor: pointer; text-decoration: underline"
                  @click="pingInfo(props.row)"
                  class="ping-cell text-primary"
                  >output</span
                >
              </q-td>
              <q-td
                v-else-if="
                  props.row.check_type === 'script' ||
                  props.row.retcode ||
                  props.row.stdout ||
                  props.row.stderr
                "
              >
                <span
                  style="cursor: pointer; text-decoration: underline"
                  @click="showScriptOutput(props.row)"
                  class="script-cell text-primary"
                  >output</span
                >
              </q-td>
              <q-td v-else-if="props.row.check_type === 'eventlog'">
                <span
                  style="cursor: pointer; text-decoration: underline"
                  @click="showEventInfo(props.row)"
                  class="eventlog-cell text-primary"
                  >output</span
                >
              </q-td>
              <q-td
                v-else-if="
                  props.row.check_type === 'cpuload' ||
                  props.row.check_type === 'memory'
                "
                >{{ props.row.history_info }}</q-td
              >
              <q-td v-else-if="props.row.more_info">{{
                props.row.more_info
              }}</q-td>
              <q-td v-else>Awaiting Output</q-td>
                <!-- last run -->             <q-td>{{
                props.row.last_run ? formatDate(props.row.last_run) : "Never"
              }}</q-td>
            </q-tr>
          </template>
        </q-table>
      </CardContent>
    </Card>
  </q-dialog>
</template>

<script>
import { useDashboardStore } from "@/stores/dashboard";
import { computed } from "vue";
import { mapState as piniaMapState } from "pinia";
import { RefreshCw, X, CheckCircle2, Info, AlertTriangle, AlertOctagon } from "lucide-vue-next";;
import ScriptOutput from "@/components/checks/ScriptOutput.vue";
import EventLogCheckOutput from "@/components/checks/EventLogCheckOutput.vue";
import PreDialog from "@/components/ui/PreDialog.vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import UiButton from "@/components/ui/Button.vue";
import { useConfigStore } from "@/stores";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";

export default {
  name: "PolicyStatus",
  components: {





AlertOctagon,




AlertTriangle,



Info,


CheckCircle2,

CardContent,
Card,UiButton, RefreshCw, X ,
    Tooltip,},
  emits: ["hide", "ok", "cancel"],
  props: {
    item: {
      required: true,
      type: Object,
    },
    type: {
      required: true,
      type: String,
      validator: function (value) {
        // The value must match one of these strings
        return ["task", "check"].includes(value);
      },
    },
  },
  setup() {
    // setup pinia store
    const formatDate = computed(() => useConfigStore().formatDate);

    return {
      formatDate,
    };
  },
  data() {
    return {
      data: [],
      columns: [
        {
          name: "agent",
          label: "Hostname",
          field: "agent",
          align: "left",
          sortable: true,
        },
        { name: "statusicon", align: "left" },
        {
          name: "status",
          label: "Status",
          field: "status",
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
          label: "Date / Time",
          field: "last_run",
          align: "left",
          sortable: true,
        },
      ],
      pagination: {
        rowsPerPage: 0,
        sortBy: "status",
        descending: false,
      },
    };
  },
  computed: {
    ...piniaMapState(useDashboardStore, ["dashInfoColor", "dashPositiveColor", "dashNegativeColor", "dashWarningColor"]),
    title() {
      return !!this.item.readable_desc
        ? this.item.readable_desc + " Status"
        : this.item.name + " Status";
    },
  },
  methods: {
    getCheckData() {
      this.$q.loading.show();
      this.$axios
        .get(`/automation/checks/${this.item.id}/status/`)
        .then((r) => {
          this.$q.loading.hide();
          this.data = r.data;
        })
        .catch(() => {
          this.$q.loading.hide();
        });
    },
    getTaskData() {
      this.$q.loading.show();
      this.$axios
        .get(`/automation/tasks/${this.item.id}/status/`)
        .then((r) => {
          this.$q.loading.hide();
          this.data = r.data;
        })
        .catch(() => {
          this.$q.loading.hide();
        });
    },
    pingInfo(check) {
      this.$q.dialog({
        component: PreDialog,
        componentProps: {
          title: check.readable_desc,
          dialogStyle: "width: 50vw; max-width: 60vw",
          message: check.more_info,
        },
      });
    },
    showEventInfo(data) {
      this.$q.dialog({
        component: EventLogCheckOutput,
        componentProps: {
          evtLogData: data,
        },
      });
    },
    showScriptOutput(script) {
      this.$q.dialog({
        component: ScriptOutput,
        componentProps: {
          scriptInfo: script,
        },
      });
    },
    refresh() {
      if (this.type === "task") {
        this.getTaskData();
      } else {
        this.getCheckData();
      }
    },
    show() {
      this.$refs.dialog.show();
    },
    hide() {
      this.$refs.dialog.hide();
    },
    onHide() {
      this.$emit("hide");
    },
  },
  mounted() {
    if (this.type === "task") {
      this.getTaskData();
    } else {
      this.getCheckData();
    }
  },
};
</script>
