<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card class="q-dialog-plugin" style="min-width: 80vw">
      <q-bar>
        {{ evtLogData.readable_desc }}
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <div v-if="evtLogData.check_result.extra_details !== null">
        <q-table
          dense
          style="height: 65vh"
          :table-class="{
            'table-bgcolor': !$q.dark.isActive,
            'table-bgcolor-dark': $q.dark.isActive,
          }"
          class="tabs-tbl-sticky"
          :filter="filter"
          :rows="evtLogData.check_result.extra_details.log"
          :columns="columns"
          v-model:pagination="pagination"
          row-key="uid"
          binary-state-sort
          virtual-scroll
          :rows-per-page-options="[0]"
          no-data-label="No event logs"
        >
          <template v-slot:top>
            <q-space />
            <q-input
              v-model="filter"
              outlined
              label="Search"
              dense
              clearable
              class="q-pr-sm"
            >
              <template v-slot:prepend>
                <Search class="text-primary" />
              </template>
            </q-input>
            <export-table-btn
              :data="evtLogData.check_result.extra_details.log"
              :columns="columns"
            />
          </template>
        </q-table>
      </div>
      <div v-else>Check has not run yet</div>
    </Card>
  </q-dialog>
</template>

<script>
// composition imports
import { ref } from "vue";
import { useDialogPluginComponent } from "quasar";

//ui imports
import ExportTableBtn from "@/components/ui/ExportTableBtn.vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import Card from "@/components/ui/Card.vue";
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
    label: "Message",
    field: "message",
    align: "left",
    sortable: true,
  },
];
export default {
  name: "EventLogCheckOutput",
  components: {


 UiButton,

 Search,
 Card, ExportTableBtn ,
    Tooltip,},
  emits: [...useDialogPluginComponent.emits],
  props: { evtLogData: !Object },
  setup() {
    // setup quasar
    const { dialogRef, onDialogHide } = useDialogPluginComponent();

    const filter = ref("");
    const pagination = ref({
      rowsPerPage: 0,
      sortBy: "time",
      descending: true,
    });

    return {
      // reactive data
      filter,
      pagination,

      // non-reactive data
      columns,

      // quasar dialog
      dialogRef,
      onDialogHide,
    };
  },
};
</script>
