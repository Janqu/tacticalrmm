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
        <q-table
          class="remote-bg-tbl-sticky"
          :table-class="{
            'table-bgcolor': !$q.dark.isActive,
            'table-bgcolor-dark': $q.dark.isActive,
          }"
          dense
          :rows="chocos"
          :columns="columns"
          v-model:pagination="pagination"
          :filter="filter"
          binary-state-sort
          hide-bottom
          virtual-scroll
          :rows-per-page-options="[0]"
          row-key="name"
        >
          <template v-slot:top-left>
            <q-input v-model="filter" outlined label="Search" dense clearable>
              <template v-slot:prepend>
                <Search />
              </template>
            </q-input>
          </template>
          <template v-slot:body="props">
            <q-tr :props="props">
              <q-td auto-width>
                <UiButton variant="ghost" size="icon" aria-label="add" @click="installSoftware(props.row.name)"><Plus class="h-4 w-4" /></UiButton>
              </q-td>
              <q-td @click="showDescription(props.row.name)">
                <span style="cursor: pointer; text-decoration: underline">{{
                  props.row.name
                }}</span>
              </q-td>
            </q-tr>
          </template>
        </q-table>
      </CardContent>
    </Card>
  </q-dialog>
</template>

<script>
import { ref, onMounted } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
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
