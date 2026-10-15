<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card class="q-dialog-plugin" style="width: 40vw; max-width: 50vw">
      <q-bar>
        Install Software
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <CardContent>
        <DataTable
          dense
          row-key="name"
          :rows="chocos"
          :columns="columns"
          :filter="filter ?? ''"
          :page-size="50"
          :page-size-options="[50, 100, 0]"
          empty-message="Keine Pakete gefunden"
        >
          <template #top>
            <div class="flex items-center gap-2 pb-2">
              <Search class="h-4 w-4 text-primary" />
              <Input v-model="filter" class="w-64" placeholder="Search" aria-label="Pakete durchsuchen" />
            </div>
          </template>
          <template #cell-install="{ row }">
            <UiButton variant="ghost" size="icon" aria-label="add" @click="installSoftware(row.name)">
              <Plus class="h-4 w-4" />
            </UiButton>
          </template>
          <template #cell-name="{ row }">
            <button type="button" class="cursor-pointer underline" @click="showDescription(row.name)">
              {{ row.name }}
            </button>
          </template>
        </DataTable>
      </CardContent>
    </Card>
  </q-dialog>
</template>

<script>
import { ref, onMounted } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import DataTable from "@/components/ui/DataTable.vue";
import Input from "@/components/ui/Input.vue";
import { useDialogPluginComponent, useQuasar } from "quasar";
import { fetchChocosSoftware, installAgentSoftware } from "@/api/software";
import { notifySuccess } from "@/utils/notify";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import { Search } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

// static data
const columns = [
  { name: "install", align: "left", label: "Install", sortable: false },
  {
    name: "name",
    align: "left",
    label: "Name",
    field: "name",
    sortable: true,
  },
];
export default {
  components: {
    DataTable,
    Input,



 UiButton,


 Search,

 CardContent,
 Card, Tooltip },
  name: "InstallSoftware",
  emits: [...useDialogPluginComponent.emits],
  props: {
    agent_id: !String,
  },
  setup(props) {
    // quasar setup
    const { dialogRef, onDialogHide } = useDialogPluginComponent();
    const $q = useQuasar();

    // install software logic
    const chocos = ref([]);
    const filter = ref("");
    const pagination = ref({
      rowsPerPage: 0,
      sortBy: "name",
      descending: false,
    });

    async function getChocos() {
      chocos.value = Object.freeze(await fetchChocosSoftware());
    }

    function showDescription(name) {
      window.open(`https://chocolatey.org/packages/${name}`, "_blank");
    }

    function installSoftware(name) {
      const data = { name: name };
      $q.dialog({
        title: `Install ${name}?`,
        persistent: true,
        ok: { label: "Install" },
        cancel: true,
      }).onOk(async () => {
        $q.loading.show();
        try {
          const result = await installAgentSoftware(props.agent_id, data);
          onDialogHide();
          notifySuccess(result, 5000);
        } catch (e) {
          console.error(e);
        }
        $q.loading.hide();
      });
    }

    onMounted(getChocos);

    return {
      // reactive data
      chocos,
      filter,
      pagination,

      // non-reactive data
      columns,

      // methods
      getChocos,
      showDescription,
      installSoftware,

      // quasar dialog
      onDialogHide,
      dialogRef,
    };
  },
};
</script>
