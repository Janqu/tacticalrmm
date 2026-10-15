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
        <DataTable
          dense
          :rows="data"
          :columns="columns"
          row-key="id"
          hide-pagination
          sort-by="status"
          empty-message="There are no agents in this policy"
        >
          <template #cell-agent="{ row }">{{ row.hostname }}</template>
          <template #cell-statusicon="{ row }">
            <template v-if="row.status === 'passing'">
              <Tooltip :content="&quot;Passing&quot;">
                <template #trigger>
                <CheckCircle2 style="font-size: 1.3rem" />
                </template>
              </Tooltip>
            </template>
            <template v-else-if="row.status === 'failing'">
              <Info v-if="row.alert_severity === 'info'" style="font-size: 1.3rem" />
              <AlertTriangle v-else-if="row.alert_severity === 'warning'" style="font-size: 1.3rem" />
              <AlertOctagon v-else style="font-size: 1.3rem" />
            </template>
          </template>
          <template #cell-status="{ row }">
            <template v-if="row.sync_status === 'syncing'">Synchronization in progress</template>
            <template v-else-if="row.sync_status === 'syncuncertain'">Synchronization outcome unknown — check agent before retrying</template>
            <template v-else-if="row.status === 'pending'">Awaiting First Synchronization</template>
            <template v-else-if="row.sync_status === 'notsynced'">Will sync on next agent checkin</template>
            <template v-else-if="row.sync_status === 'synced'">Synced with agent</template>
            <template v-else-if="row.sync_status === 'pendingdeletion'">Pending deletion on agent</template>
            <template v-else-if="row.sync_status === 'initial'">Waiting for task creation on agent</template>
          </template>
          <template #cell-moreinfo="{ row }">
            <span
              v-if="row.check_type === 'ping'"
              style="cursor: pointer; text-decoration: underline"
              @click="pingInfo(row)"
              class="ping-cell text-primary"
              >output</span
            >
            <span
              v-else-if="row.check_type === 'script' || row.retcode || row.stdout || row.stderr"
              style="cursor: pointer; text-decoration: underline"
              @click="showScriptOutput(row)"
              class="script-cell text-primary"
              >output</span
            >
            <span
              v-else-if="row.check_type === 'eventlog'"
              style="cursor: pointer; text-decoration: underline"
              @click="showEventInfo(row)"
              class="eventlog-cell text-primary"
              >output</span
            >
            <template v-else-if="row.check_type === 'cpuload' || row.check_type === 'memory'">{{ row.history_info }}</template>
            <template v-else-if="row.more_info">{{ row.more_info }}</template>
            <template v-else>Awaiting Output</template>
          </template>
          <template #cell-datetime="{ row }">{{ row.last_run ? formatDate(row.last_run) : "Never" }}</template>
        </DataTable>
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
import DataTable from "@/components/ui/DataTable.vue";
import { openDialog } from "@/composables/dialog";

export default {
  name: "PolicyStatus",
  components: {





AlertOctagon,




AlertTriangle,



Info,


CheckCircle2,

CardContent,
Card,UiButton, RefreshCw, X ,
    Tooltip, DataTable,},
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
        { name: "statusicon", label: "", align: "left", sortable: false },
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
      openDialog(EventLogCheckOutput, {
        componentProps: {
          evtLogData: data,
        },
      });
    },
    showScriptOutput(script) {
      openDialog(ScriptOutput, {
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
