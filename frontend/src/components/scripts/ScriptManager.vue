<template>
  <Card class="q-dialog-plugin" id="script-manager-card" :style="{
      width: `${$q.screen.width - 100}px`,
      'max-width': `${$q.screen.width - 100}px`,
      height: `${$q.screen.height - 100}px`,
      'max-height': `${$q.screen.height - 100}px`,
    }">
    <q-bar>
      <UiButton variant="ghost" size="icon" aria-label="refresh" @click="getScripts" class="q-mr-sm"><RefreshCw class="h-4 w-4" /></UiButton>Script Manager
      <q-space />
      <Tooltip :content="&quot;Close&quot;">
        <template #trigger>
        <UiButton variant="ghost" size="icon" aria-label="close" @click="onDialogHide"><X class="h-4 w-4" /></UiButton>
        </template>
      </Tooltip>
    </q-bar>
    <div class="row q-pt-xs q-pl-xs">
        <q-btn-dropdown icon="add" label="New" no-caps dense flat>
          <q-list dense>
            <q-item clickable v-close-popup @click="newScriptModal">
              <q-item-section side>
                <Plus class="h-3 w-3" />
              </q-item-section>
              <q-item-section>
                <q-item-label>New Script</q-item-label>
              </q-item-section>
            </q-item>
            <q-item clickable v-close-popup @click="uploadScriptModal">
              <q-item-section side>
                <CloudUpload class="h-3 w-3" />
              </q-item-section>
              <q-item-section>
                <q-item-label>Upload Script</q-item-label>
              </q-item-section>
            </q-item>
          </q-list>
        </q-btn-dropdown>
        <UiButton variant="ghost" class="q-ml-sm" @click="ScriptSnippetModal"><FileCode class="h-4 w-4" />Script Snippets</UiButton>
        <q-btn
          dense
          flat
          no-caps
          class="q-ml-sm"
          :label="tableView ? 'Folder View' : 'Table View'"
          :icon="tableView ? 'folder' : 'list'"
          @click="tableView = !tableView"
        />
        <q-btn
          dense
          flat
          no-caps
          class="q-ml-sm"
          :label="
            showCommunityScripts
              ? 'Hide Community Scripts'
              : 'Show Community Scripts'
          "
          :icon="showCommunityScripts ? 'visibility_off' : 'visibility'"
          @click="setShowCommunityScripts(!showCommunityScripts)"
        />

        <q-btn
          dense
          flat
          no-caps
          class="q-ml-sm"
          :label="
            showHiddenScripts ? 'Hide Hidden Scripts' : 'Show Hidden Scripts'
          "
          :icon="showHiddenScripts ? 'visibility_off' : 'visibility'"
          @click="showHiddenScripts = !showHiddenScripts"
        />

        <q-space />
        <q-input
          v-model="search"
          style="width: 300px"
          label="Search"
          dense
          outlined
          clearable
          class="q-pr-md q-pb-xs"
        >
          <template v-slot:prepend>
            <Search class="text-primary" />
          </template>
        </q-input>
      </div>
                        
      <div
        v-if="!tableView"
        class="scroll q-pl-xs"
        :style="{
          'max-height': `${$q.screen.height - 182}px`,
          'min-height': `${$q.screen.height - 382}px`,
        }"
      >
        <q-tree
          ref="folderTree"
          :nodes="tree"
          :filter="search"
          no-connectors
          node-key="id"
          v-model:expanded="expanded"
          no-results-label="No Scripts Found"
          no-nodes-label="No Scripts Found"
        >
          <template v-slot:header-script="props">
            <div
              class="cursor-pointer"
              @dblclick="
                props.node.script_type === 'builtin'
                  ? viewCodeModal(props.node)
                  : editScriptModal(props.node)
              "
            >
              <Star class="h-4 w-4 q-px-sm" v-if="props.node.favorite" />
              <Star class="h-4 w-4 q-px-sm" v-else
                 />

              <Terminal class="text-primary" v-if="props.node.shell === 'powershell'" />
              <Code class="text-primary" v-else-if="props.node.shell === 'python'" />
              <Monitor class="text-primary" v-else-if="props.node.shell === 'cmd'" />
              <Terminal class="text-primary" v-else-if="props.node.shell === 'shell'" />
              <Code class="text-primary" v-else-if="props.node.shell === 'nushell'" />
              <FileCode class="text-primary" v-else-if="props.node.shell === 'deno'" />

                                               
              <img
                v-if="props.node.script_type === 'builtin'"
                class="vertical-middle"
                :src="trmmLogo"
                style="height: 20px; max-width: 20px"
              />

              <span
                class="q-pl-xs text-weight-bold"
                :style="{ color: props.node.hidden ? 'grey' : '' }"
                >{{ props.node.name }}</span
              >
              <span class="q-pl-xs">{{ props.node.description }}</span>
            </div>

                                 
            <q-menu context-menu>
              <q-list dense style="min-width: 200px">
                <q-item
                  clickable
                  v-close-popup
                  @click="viewCodeModal(props.node)"
                >
                  <q-item-section side>
                    <Eye />
                  </q-item-section>
                  <q-item-section>View Code</q-item-section>
                </q-item>

                <q-item
                  clickable
                  v-close-popup
                  @click="cloneScriptModal(props.node)"
                >
                  <q-item-section side>
                    <Copy />
                  </q-item-section>
                  <q-item-section>Clone</q-item-section>
                </q-item>

                <q-item
                  clickable
                  v-close-popup
                  @click="editScriptModal(props.node)"
                  :disable="props.node.script_type === 'builtin'"
                >
                  <q-item-section side>
                    <Pencil />
                  </q-item-section>
                  <q-item-section>Edit</q-item-section>
                </q-item>

                <q-item
                  clickable
                  v-close-popup
                  @click="deleteScript(props.node)"
                  :disable="props.node.script_type === 'builtin'"
                >
                  <q-item-section side>
                    <Trash2 />
                  </q-item-section>
                  <q-item-section>Delete</q-item-section>
                </q-item>

                <q-separator></q-separator>

                <q-item
                  clickable
                  v-close-popup
                  @click="favoriteScript(props.node)"
                >
                  <q-item-section side>
                    <Star />
                  </q-item-section>
                  <q-item-section>{{
                    props.node.favorite
                      ? "Remove as Favorite"
                      : "Add as Favorite"
                  }}</q-item-section>
                </q-item>

                <q-item
                  clickable
                  v-close-popup
                  @click="exportScript(props.node)"
                >
                  <q-item-section side>
                    <CloudDownload />
                  </q-item-section>
                  <q-item-section>Download Script</q-item-section>
                </q-item>

                <q-separator />

                <q-item clickable v-close-popup @click="hideScript(props.node)">
                  <q-item-section side>
                    <component :is="
                        props.node.hidden ? 'visibility' : 'visibility_off'
                      " />
                  </q-item-section>
                  <q-item-section>{{
                    props.node.hidden ? "Show Script" : "Hide Script"
                  }}</q-item-section>
                </q-item>

                <q-separator></q-separator>

                <q-item clickable v-close-popup>
                  <q-item-section>Close</q-item-section>
                </q-item>
              </q-list>
            </q-menu>
          </template>
        </q-tree>
      </div>
      <tactical-table
        v-if="tableView"
        dense
        :style="{ 'max-height': `${$q.screen.height - 182}px` }"
        :rows="visibleScripts"
        :columns="columns"
        :loading="loading"
        :pagination="{ rowsPerPage: 0, sortBy: 'favorite', descending: true }"
        :filter="search"
        row-key="id"
        binary-state-sort
        virtual-scroll
        :rows-per-page-options="[0]"
        column-select
        :storage-key="storageKey"
      >
        <template v-slot:header-cell-favorite="props">
          <q-th :props="props" auto-width>
            <Star class="h-4 w-4" />
          </q-th>
        </template>

        <template v-slot:header-cell-shell="props">
          <q-th :props="props" auto-width> Shell </q-th>
        </template>

        <template v-slot:no-data> No Scripts Found </template>
        <template v-slot:body="props">
                             
          <q-tr
            :props="props"
            @dblclick="
              props.row.script_type === 'builtin'
                ? viewCodeModal(props.row)
                : editScriptModal(props.row)
            "
            class="cursor-pointer"
          >
                                 
            <q-menu context-menu>
              <q-list dense style="min-width: 200px">
                <q-item
                  clickable
                  v-close-popup
                  @click="viewCodeModal(props.row)"
                >
                  <q-item-section side>
                    <Eye />
                  </q-item-section>
                  <q-item-section>View Code</q-item-section>
                </q-item>

                <q-item
                  clickable
                  v-close-popup
                  @click="cloneScriptModal(props.row)"
                >
                  <q-item-section side>
                    <Copy />
                  </q-item-section>
                  <q-item-section>Clone</q-item-section>
                </q-item>

                <q-item
                  clickable
                  v-close-popup
                  @click="editScriptModal(props.row)"
                  :disable="props.row.script_type === 'builtin'"
                >
                  <q-item-section side>
                    <Pencil />
                  </q-item-section>
                  <q-item-section>Edit</q-item-section>
                </q-item>

                <q-item
                  clickable
                  v-close-popup
                  @click="deleteScript(props.row)"
                  :disable="props.row.script_type === 'builtin'"
                >
                  <q-item-section side>
                    <Trash2 />
                  </q-item-section>
                  <q-item-section>Delete</q-item-section>
                </q-item>

                <q-separator></q-separator>

                <q-item
                  clickable
                  v-close-popup
                  @click="favoriteScript(props.row)"
                >
                  <q-item-section side>
                    <Star />
                  </q-item-section>
                  <q-item-section>{{
                    props.row.favorite
                      ? "Remove as Favorite"
                      : "Add as Favorite"
                  }}</q-item-section>
                </q-item>

                <q-item
                  clickable
                  v-close-popup
                  @click="exportScript(props.row)"
                >
                  <q-item-section side>
                    <CloudDownload />
                  </q-item-section>
                  <q-item-section>Download Script</q-item-section>
                </q-item>

                <q-separator />

                <q-item clickable v-close-popup @click="hideScript(props.row)">
                  <q-item-section side>
                    <component :is="props.row.hidden ? 'visibility' : 'visibility_off'" />
                  </q-item-section>
                  <q-item-section>{{
                    props.row.hidden ? "Show Script" : "Hide Script"
                  }}</q-item-section>
                </q-item>

                <q-separator></q-separator>

                <q-item clickable v-close-popup>
                  <q-item-section>Close</q-item-section>
                </q-item>
              </q-list>
            </q-menu>
                             
            <q-td key="favorite" :props="props">
              <Star class="h-4 w-4" v-if="props.row.favorite" />
            </q-td>
                               
            <q-td key="shell" :props="props">
              <Terminal class="h-4 w-4 text-primary" v-if="props.row.shell === 'powershell'" />
              <Code class="h-4 w-4 text-primary" v-else-if="props.row.shell === 'python'" />
              <Monitor class="h-4 w-4 text-primary" v-else-if="props.row.shell === 'cmd'" />
              <Terminal class="h-4 w-4 text-primary" v-else-if="props.row.shell === 'shell'" />
              <Code class="h-4 w-4 text-primary" v-else-if="props.row.shell === 'nushell'" />
              <FileCode class="h-4 w-4 text-primary" v-else-if="props.row.shell === 'deno'" />
            </q-td>
                                        
            <q-td key="supported_platforms" :props="props">
              <q-badge
                v-if="
                  !props.row.supported_platforms ||
                  props.row.supported_platforms.length === 0
                "
                >All</q-badge
              >
              <q-badge
                v-else
                v-for="plat in props.row.supported_platforms"
                :key="plat"
                color="primary"
                class="q-pr-xs"
                >{{ capitalize(plat) }}</q-badge
              >
            </q-td>
                         
            <Tooltip :content="&quot;ID: {{ props.row.id }}&quot;">
              <template #trigger>
              <q-td
                key="name"
                :props="props"
                :style="{ color: props.row.hidden ? 'grey' : '' }"
              >
                                                 
                <img
                  v-if="props.row.script_type === 'builtin'"
                  :src="trmmLogo"
                  style="height: 20px; max-width: 20px"
                />
                {{ truncateText(props.row.name, 50) }}
                <q-tooltip
                  v-if="props.row.name.length >= 50"
                  style="font-size: 12px"
                >
                  {{ props.row.name }}
                </q-tooltip>
              </q-td>
              </template>
            </Tooltip>
                         
            <q-td key="args" :props="props">
              <span v-if="props.row.args.length > 0">
                {{ truncateText(props.row.args.toString(), 30) }}
                <q-tooltip
                  v-if="props.row.args.toString().length >= 30"
                  style="font-size: 12px"
                >
                  {{ props.row.args }}
                </q-tooltip>
              </span>
            </q-td>

            <q-td key="category" :props="props">{{ props.row.category }}</q-td>
            <q-td key="desc" :props="props">
              {{ truncateText(props.row.description, 30) }}
              <q-tooltip
                v-if="props.row.description.length >= 30"
                style="font-size: 12px"
                >{{ props.row.description }}</q-tooltip
              >
            </q-td>
            <q-td key="default_timeout" :props="props">{{
              props.row.default_timeout
            }}</q-td>
            <q-td></q-td>
          </q-tr>
        </template>
      </tactical-table>
  </Card>
</template>

<script>
// composition imports
import { ref, computed, onMounted } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useQuasar, exportFile } from "quasar";
import { useDialogComponent, openDialog } from "@/composables/dialog";
import { useStorage } from "@vueuse/core";
import {
  fetchScripts,
  editScript,
  downloadScript,
  removeScript,
} from "@/api/scripts";
import { capitalize, truncateText } from "@/utils/format";
import { notifySuccess } from "@/utils/notify";

// ui imports
import ScriptUploadModal from "@/components/scripts/ScriptUploadModal.vue";
import ScriptFormModal from "@/components/scripts/ScriptFormModal.vue";
import ScriptSnippets from "@/components/scripts/ScriptSnippets.vue";
import TacticalTable from "@/core/dashboard/ui/TacticalTable.vue";

import trmmLogo from "@/assets/trmm_256.png";
import { useConfigStore } from "@/stores";
import Card from "@/components/ui/Card.vue";
import { Plus, CloudUpload, Search, Star, Terminal, Code, Monitor, FileCode, Eye, Copy, Pencil, Trash2, CloudDownload } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

// static data
const columns = [
  {
    name: "favorite",
    label: "Favorites",
    field: "favorite",
    align: "left",
    sortable: true,
  },
  {
    name: "shell",
    label: "Shell",
    field: "shell",
    align: "left",
    sortable: true,
  },
  {
    name: "supported_platforms",
    label: "Platforms",
    field: "supported_platforms",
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
    name: "args",
    label: "Default Args",
    field: "args",
    align: "left",
    sortable: true,
  },
  {
    name: "category",
    label: "Category",
    field: "category",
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
  {
    name: "default_timeout",
    label: "Default Timeout (seconds)",
    field: "default_timeout",
    align: "left",
    sortable: true,
  },
];

export default {
  name: "ScriptManager",
  components: {















    UiButton,














    CloudDownload,













    Trash2,












    Pencil,











    Copy,










    Eye,









    FileCode,








    Monitor,







    Code,






    Terminal,





    Star,




    Search,



    CloudUpload,


    Plus,

    Card,
    TacticalTable,
  
    Tooltip,},
  emits: ["ok", "hide"],
  setup() {
    // setup vuex store
    const showCommunityScripts = computed(
      () => useConfigStore().showCommunityScripts,
    );

    // setup quasar plugins
    const { onDialogHide } = useDialogComponent();
    const $q = useQuasar();

    // script manager logic
    const scripts = ref([]);
    const showHiddenScripts = ref(false);

    async function getScripts() {
      loading.value = true;
      try {
        scripts.value = await fetchScripts({ showHiddenScripts: true });
      } catch (e) {
        console.error(e);
      }
      loading.value = false;
    }

    async function favoriteScript(script) {
      loading.value = true;
      const notifyText = !script.favorite
        ? "Script was favorited!"
        : "Script was removed as a favorite!";
      try {
        await editScript({
          id: script.id,
          favorite: !script.favorite,
        });
        await getScripts();
        notifySuccess(notifyText);
      } catch (e) {}

      loading.value = false;
    }

    async function hideScript(script) {
      loading.value = true;
      const notifyText = !script.hidden
        ? "Script was hidden!"
        : "Script was unhidden!";
      try {
        await editScript({
          id: script.id,
          hidden: !script.hidden,
        });
        await getScripts();
        notifySuccess(notifyText);
      } catch (e) {}

      loading.value = false;
    }

    function deleteScript(script) {
      $q.dialog({
        title: `Delete script: ${script.name}?`,
        cancel: true,
        ok: { label: "Delete", color: "negative" },
      }).onOk(async () => {
        loading.value = true;
        try {
          const data = await removeScript(script.id);
          notifySuccess(data);
          getScripts();
        } catch (e) {}

        loading.value = false;
      });
    }

    async function exportScript(script) {
      loading.value = true;

      try {
        const { code, filename } = await downloadScript(script.id);
        exportFile(filename, new Blob([code]), {
          mimeType: "text/plain;charset=utf-8",
        });
      } catch (e) {
        console.error(e);
      }
      loading.value = false;
    }

    // table and tree view setup
    const storageKey = "scriptmanager_";
    const search = ref("");
    const tableView = useStorage(`${storageKey}tableView`, true);
    const expanded = useStorage(`${storageKey}expanded`, []);
    const loading = ref(false);

    const visibleScripts = computed(() => {
      if (showHiddenScripts.value) {
        return showCommunityScripts.value
          ? scripts.value
          : scripts.value.filter((i) => i.script_type !== "builtin");
      } else {
        return showCommunityScripts.value
          ? scripts.value.filter((i) => !i.hidden)
          : scripts.value.filter(
              (i) => i.script_type !== "builtin" && !i.hidden,
            );
      }
    });

    const categories = computed(() => {
      let list = [];
      visibleScripts.value.forEach((script) => {
        if (!!script.category && !list.includes(script.category)) {
          list.push(script.category);
        }
      });
      return list;
    });

    const tree = computed(() => {
      if (tableView.value || visibleScripts.value.length === 0) {
        return [];
      } else {
        let nodes = [];

        // copy scripts and categories to new array
        let scriptsTemp = Object.assign([], visibleScripts.value);
        let categoriesTemp = Object.assign([], categories.value);

        // add Unassigned category
        categoriesTemp.push("Unassigned");

        const sortedCategories = categoriesTemp.sort();

        // sort by name property
        const sortedScripts = scriptsTemp.sort(function (a, b) {
          const nameA = a.name.toUpperCase();
          const nameB = b.name.toUpperCase();

          if (nameA < nameB) {
            return -1;
          }
          if (nameA > nameB) {
            return 1;
          }
          // names must be equal
          return 0;
        });

        sortedCategories.forEach((category) => {
          let temp = {
            icon: "folder",
            iconColor: "yellow-9",
            label: category,
            selectable: false,
            id: category,
            children: [],
          };

          for (let x = 0; x < sortedScripts.length; x++) {
            if (sortedScripts[x].category === category) {
              temp.children.push({
                label: sortedScripts[x].name,
                header: "script",
                ...sortedScripts[x],
              });
            } else if (
              category === "Unassigned" &&
              !sortedScripts[x].category
            ) {
              temp.children.push({
                label: sortedScripts[x].name,
                header: "script",
                ...sortedScripts[x],
              });
            }
          }

          nodes.push(temp);
        });

        return nodes;
      }
    });

    // dialog open functions
    function viewCodeModal(script) {
      openDialog(ScriptFormModal, {
        maximized: true,
        noEscapeDismiss: true,
        componentProps: {
          script: script,
          readonly: true,
        },
      });
    }

    function newScriptModal() {
      openDialog(ScriptFormModal, {
        maximized: true,
        noEscapeDismiss: true,
        componentProps: {
          categories: categories.value,
          readonly: false,
        },
      }).onOk(() => {
        getScripts();
      });
    }

    function editScriptModal(script) {
      openDialog(ScriptFormModal, {
        maximized: true,
        noEscapeDismiss: true,
        componentProps: {
          script: script,
          categories: categories.value,
          readonly: false,
        },
      }).onOk(() => {
        getScripts();
      });
    }

    function cloneScriptModal(script) {
      openDialog(ScriptFormModal, {
        maximized: true,
        noEscapeDismiss: true,
        componentProps: {
          script: script,
          categories: categories.value,
          readonly: false,
          clone: true,
        },
      }).onOk(() => {
        getScripts();
      });
    }

    function uploadScriptModal() {
      openDialog(ScriptUploadModal, {
        width: "40vw",
        componentProps: {
          categories: categories.value,
        },
      }).onOk(() => {
        getScripts();
      });
    }

    function ScriptSnippetModal() {
      openDialog(ScriptSnippets);
    }

    // component life cycle hooks
    onMounted(getScripts);

    return {
      // reactive data
      search,
      tableView,
      expanded,
      loading,
      showCommunityScripts,
      showHiddenScripts,
      trmmLogo,

      // computed
      visibleScripts,

      // non-reactive data
      columns,
      storageKey,

      // api methods
      getScripts,
      deleteScript,
      favoriteScript,
      hideScript,
      exportScript,

      // dialog methods
      viewCodeModal,
      newScriptModal,
      editScriptModal,
      cloneScriptModal,
      uploadScriptModal,
      ScriptSnippetModal,

      // table and tree view methods
      tree,
      setShowCommunityScripts: (show) =>
        useConfigStore().setShowCommunityScripts(show),

      // helper methods
      truncateText,
      capitalize,

      // quasar dialog plugin
      onDialogHide,
    };
  },
};
</script>
