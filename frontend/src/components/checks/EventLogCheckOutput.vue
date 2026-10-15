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
        <DataTable
          dense
          row-key="uid"
          :rows="evtLogData.check_result.extra_details.log"
          :columns="columns"
          :filter="filter ?? ''"
          :page-size="0"
          :page-size-options="[0, 50, 100]"
          empty-message="No event logs"
        >
          <template #top>
            <div class="flex items-center justify-end gap-2 pb-2">
              <Search class="h-4 w-4 text-primary" />
              <Input v-model="filter" class="w-64" placeholder="Search" aria-label="Ereignisprotokoll durchsuchen" />
              <export-table-btn
                :data="evtLogData.check_result.extra_details.log"
                :columns="columns"
              />
            </div>
          </template>
        </DataTable>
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
import DataTable from "@/components/ui/DataTable.vue";
import Input from "@/components/ui/Input.vue";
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
    DataTable,
    Input,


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
