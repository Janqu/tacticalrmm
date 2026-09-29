<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card class="q-dialog-plugin" :style="{
        width: `${$q.screen.width - 300}px`,
        'max-width': `${$q.screen.width - 300}px`,
        height: `${$q.screen.height - 300}px`,
        'max-height': `${$q.screen.height - 300}px`,
      }">
      <q-bar>
        <UiButton variant="ghost" size="icon" aria-label="refresh" @click="getSnippets" class="q-mr-sm"><RefreshCw class="h-4 w-4" /></UiButton>Script Snippets
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <q-table
        dense
        :table-class="{
          'table-bgcolor': !$q.dark.isActive,
          'table-bgcolor-dark': $q.dark.isActive,
        }"
        :style="{ 'max-height': `${$q.screen.height - 300 - 32}px` }"
        class="tbl-sticky"
        :rows="snippets"
        :columns="columns"
        :loading="loading"
        :pagination="{ rowsPerPage: 0, sortBy: 'name', descending: true }"
        row-key="id"
        binary-state-sort
        virtual-scroll
        :rows-per-page-options="[0]"
      >
        <template v-slot:top>
          <UiButton variant="ghost" @click="newSnippetModal"><Plus class="h-4 w-4" />New</UiButton>
        </template>
        <template v-slot:header-cell-shell="props">
          <q-th :props="props" auto-width> Shell </q-th>
        </template>

        <template v-slot:body="props">
                             
          <q-tr
            :props="props"
            @dblclick="editSnippetModal(props.row)"
            class="cursor-pointer"
          >
                                 
            <q-menu context-menu>
              <q-list dense style="min-width: 200px">
                <q-item
                  clickable
                  v-close-popup
                  @click="editSnippetModal(props.row)"
                >
                  <q-item-section side>
                    <Pencil />
                  </q-item-section>
                  <q-item-section>Edit</q-item-section>
                </q-item>

                <q-item
                  clickable
                  v-close-popup
                  @click="deleteSnippet(props.row)"
                >
                  <q-item-section side>
                    <Trash2 />
                  </q-item-section>
                  <q-item-section>Delete</q-item-section>
                </q-item>

                <q-item clickable v-close-popup>
                  <q-item-section>Close</q-item-section>
                </q-item>
              </q-list>
            </q-menu>
            <q-td>
              <Terminal class="h-4 w-4 text-primary" v-if="props.row.shell === 'powershell'" />
              <Code class="h-4 w-4 text-primary" v-else-if="props.row.shell === 'python'" />
              <Monitor class="h-4 w-4 text-primary" v-else-if="props.row.shell === 'cmd'" />
              <Terminal class="h-4 w-4 text-primary" v-else-if="props.row.shell === 'shell'" />
              <Terminal class="h-4 w-4 text-primary" v-else-if="props.row.shell === 'nushell'" />
              <FileCode class="h-4 w-4 text-primary" v-else-if="props.row.shell === 'deno'" />
            </q-td>
                         
            <q-td>{{ props.row.name }}</q-td>
            <q-td>{{ props.row.desc }}</q-td>
          </q-tr>
        </template>
      </q-table>
    </Card>
  </q-dialog>
</template>

<script>
// composition imports
import { ref, onMounted } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useQuasar, useDialogPluginComponent } from "quasar";
import { fetchScriptSnippets, removeScriptSnippet } from "@/api/scripts";
import { notifySuccess } from "@/utils/notify";

// ui imports
import ScriptSnippetFormModal from "@/components/scripts/ScriptSnippetFormModal.vue";
import Card from "@/components/ui/Card.vue";
import { Pencil, Trash2, Terminal, Code, Monitor, FileCode } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

// static data
const columns = [
  {
    name: "shell",
    label: "Shell",
    field: "shell",
    align: "left",
    sortable: true,
  },
  {
    name: "name",
    label: "Name",
    field: "name",
    align: "left",
    sortable: true,
  },
  {
    name: "desc",
    label: "Description",
    field: "description",
    align: "left",
    sortable: false,
  },
];

export default {
  components: {







 UiButton,






 FileCode,





 Monitor,




 Code,



 Terminal,


 Trash2,

 Pencil,
 Card, Tooltip },
  name: "ScriptSnippetManager",
  emits: [...useDialogPluginComponent.emits],
  setup() {
    // setup quasar plugins
    const { dialogRef, onDialogHide } = useDialogPluginComponent();
    const $q = useQuasar();

    // script snippet manager logic
    const snippets = ref([]);

    async function getSnippets() {
      loading.value = true;
      try {
        snippets.value = await fetchScriptSnippets();
      } catch (e) {
        console.error(e);
      }
      loading.value = false;
    }

    function deleteSnippet(snippet) {
      $q.dialog({
        title: `Delete script snippet: ${snippet.name}?`,
        cancel: true,
        ok: { label: "Delete", color: "negative" },
      }).onOk(async () => {
        loading.value = true;
        try {
          const data = await removeScriptSnippet(snippet.id);
          notifySuccess(data);
          getSnippets();
        } catch (e) {}

        loading.value = false;
      });
    }

    // table setup
    const loading = ref(false);

    function newSnippetModal() {
      $q.dialog({
        component: ScriptSnippetFormModal,
      }).onOk(() => {
        getSnippets();
      });
    }

    function editSnippetModal(snippet) {
      $q.dialog({
        component: ScriptSnippetFormModal,
        componentProps: {
          snippet,
        },
      }).onOk(getSnippets);
    }

    // component life cycle hooks
    onMounted(getSnippets);

    return {
      // reactive data
      snippets,
      loading,

      // non-reactive data
      columns,

      // api methods
      getSnippets,
      deleteSnippet,

      // dialog methods
      newSnippetModal,
      editSnippetModal,

      // quasar dialog plugin
      dialogRef,
      onDialogHide,
    };
  },
};
</script>
