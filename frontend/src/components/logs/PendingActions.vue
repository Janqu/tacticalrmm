<template>
    <Card class="q-dialog-plugin" style="height: 70vh; min-width: 70vw">
      <div class="flex items-center gap-2 px-4 py-2 min-h-10 text-sm">
          <UiButton variant="ghost" size="icon" aria-label="refresh" @click="getPendingActions" class="mr-2"><RefreshCw class="h-4 w-4" /></UiButton>
          {{
            agent
              ? `Pending Actions for ${agent.hostname}`
              : "All Pending Actions"
          }}
          <div class="flex-1 min-w-0" />
          <UiButton variant="ghost" size="icon" aria-label="close" @click="onDialogHide"><X class="h-4 w-4" /></UiButton>
        </div>
        <DataTable
          dense
          :rows="filteredActions"
          :columns="columns"
          :visible-columns="visibleColumns"
          sort-by="status"
          row-key="id"
          :page-size="0"
          :page-size-options="[0, 50, 100]"
          empty-message="No Pending Actions"
          :loading="loading"
          row-class="cursor-pointer"
        >
          <template v-slot:top>
            <div class="flex-1 min-w-0" />
            <q-btn
              :label="
                showCompleted
                  ? `Hide ${completedCount} Completed`
                  : `Show ${completedCount} Completed`
              "
              :icon="showCompleted ? 'visibility_off' : 'visibility'"
              @click="showCompleted = !showCompleted"
              dense
              flat
            />
          </template>

          <template #row-menu="{ row }">
            <q-menu context-menu auto-close>
              <q-list dense>
                <q-item
                  :disable="
                    row.status === 'completed' ||
                    row.action_type === 'agentinstall'
                  "
                  clickable
                  @click="cancelPendingAction(row)"
                >
                  <q-item-section side>
                    <Trash2 class="h-3 w-3" />
                  </q-item-section>
                  <q-item-section>Cancel Action</q-item-section>
                </q-item>
                <Separator />
                <q-item clickable v-close-popup>
                  <q-item-section>Close</q-item-section>
                </q-item>
              </q-list>
            </q-menu>
          </template>

          <template #cell-type="{ row }">
            <Power v-if="row.action_type === 'schedreboot'" class="h-4 w-4" />
            <RefreshCw v-else-if="row.action_type === 'agentupdate'" class="h-4 w-4" />
            <Download v-else-if="row.action_type === 'chocoinstall'" class="h-4 w-4" />
          </template>

          <template #cell-due="{ row }">
            <template v-if="row.status !== 'completed'">
              <span v-if="row.action_type === 'agentupdate'">{{
                getNextAgentUpdateTime()
              }}</span>
              <span v-else>{{
                row.action_type === "schedreboot"
                  ? formatDate(row.due)
                  : row.due
              }}</span>
            </template>
            <template v-else>Completed</template>
          </template>

          <template #cell-details="{ row }">
            <UiButton
              v-if="row.action_type === 'chocoinstall' && row.status === 'completed'"
              variant="default"
              size="sm"
              @click="showOutput(row.details.output)"
            ><Eye class="h-4 w-4" />View output</UiButton>
          </template>
        </DataTable>
      </Card>
</template>

<script>
// composition imports
import { ref, computed, onMounted } from "vue";
import { useQuasar } from "quasar";
import { useDialogComponent, openDialog } from "@/composables/dialog";
import {
  fetchPendingActions,
  fetchAgentPendingActions,
  deletePendingAction,
} from "@/api/logs";
import { getNextAgentUpdateTime } from "@/utils/format";
import { notifySuccess } from "@/utils/notify";
import PreDialog from "@/components/ui/PreDialog.vue";
import AreYouSureDialog from "@/components/ui/AreYouSureDialog.vue";
import { useConfigStore } from "@/stores";
import Separator from "@/components/ui/Separator.vue";
import Card from "@/components/ui/Card.vue";
import DataTable from "@/components/ui/DataTable.vue";
import { Trash2, Power, RefreshCw, Download, Eye } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

// static data
const columns = [
  { name: "id", field: "id" },
  { name: "status", field: "status" },
  {
    name: "type",
    label: "Type",
    field: "action_type",
    align: "left",
    sortable: true,
  },
  { name: "due", label: "Due", field: "due", align: "left", sortable: true },
  {
    name: "desc",
    label: "Description",
    field: "description",
    align: "left",
    sortable: true,
  },
  {
    name: "agent",
    label: "Agent",
    field: "hostname",
    align: "left",
    sortable: true,
  },
  {
    name: "client",
    label: "Client",
    field: "client",
    align: "left",
    sortable: true,
  },
  { name: "site", label: "Site", field: "site", align: "left", sortable: true },
  { name: "details", field: "details", align: "left", sortable: false },
];

export default {
  components: {
    DataTable,
    Eye,





    UiButton,





    Download,




    RefreshCw,



    Power,


    Trash2,

    Card,
    Separator,
    AreYouSureDialog,
  },
  name: "PendingActions",
  emits: ["ok", "hide"],
  props: {
    agent: Object,
  },
  setup(props) {
    // setup dialog
    const { onDialogHide } = useDialogComponent();
    const $q = useQuasar();

    // vuex store
    const formatDate = computed(() => useConfigStore().formatDate);

    // pending actions logic
    const actions = ref([]);
    const showCompleted = ref(false);
    const loading = ref(false);
    const completedCount = computed(() => {
      try {
        return actions.value.filter((action) => action.status === "completed")
          .length;
      } catch (e) {
        console.error(e);
        return 0;
      }
    });

    const visibleColumns = computed(() => {
      if (props.agent) return ["type", "due", "desc", "details"];
      else return ["type", "due", "desc", "agent", "client", "site", "details"];
    });

    const filteredActions = computed(() => {
      if (showCompleted.value) return actions.value;
      else
        return actions.value.filter((action) => action.status !== "completed");
    });

    function showOutput(details) {
      $q.dialog({
        component: PreDialog,
        componentProps: {
          title: "Pending Action Output Details",
          dialogStyle: "width: 75vw; max-width: 85vw; max-height: 65vh;",
          message: details,
        },
      });
    }

    async function getPendingActions() {
      loading.value = true;
      try {
        actions.value = props.agent
          ? await fetchAgentPendingActions(props.agent.agent_id)
          : await fetchPendingActions();
      } catch (e) {
        console.error(e);
      }
      loading.value = false;
    }

    function cancelPendingAction(action) {
      openDialog(AreYouSureDialog, {
        componentProps: {
          title: "Are you sure?",
          message: "Delete this pending action?",
          okLabel: "Delete",
        },
      }).onOk(async () => {
        loading.value = true;
        try {
          const result = await deletePendingAction(action.id);
          notifySuccess(result);
          await getPendingActions();
          useConfigStore().refreshDashboard();
        } catch (e) {
          console.error(e);
        }
        loading.value = false;
      });
    }

    onMounted(getPendingActions);

    return {
      // reactive data
      filteredActions,
      loading,
      showCompleted,
      completedCount,
      visibleColumns,

      // methods
      showOutput,
      getPendingActions,
      cancelPendingAction,
      getNextAgentUpdateTime,
      formatDate,

      // non-reactive data
      columns,

      // dialog
      onDialogHide,
    };
  },
};
</script>
