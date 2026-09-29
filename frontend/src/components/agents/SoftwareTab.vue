<template>
  <div v-if="!selectedAgent" class="p-2">No agent selected</div>
  <div v-else-if="agentPlatform.toLowerCase() !== 'windows'" class="p-2">
    Only supported for Windows agents at this time
  </div>
  <div v-else>
    <q-table
      :table-class="{
        'table-bgcolor': !$q.dark.isActive,
        'table-bgcolor-dark': $q.dark.isActive,
      }"
      class="tabs-tbl-sticky"
      dense
      :rows="software"
      :columns="columns"
      :filter="filter"
      :style="{ 'max-height': tabHeight }"
      v-model:pagination="pagination"
      binary-state-sort
      row-key="id"
      virtual-scroll
      :rows-per-page-options="[0]"
      :loading="loading"
    >
      <template v-slot:loading>
        <q-inner-loading showing color="primary" />
      </template>

      <template v-slot:top>
        <UiButton variant="ghost" size="icon" aria-label="refresh" class="mr-2" @click="refreshSoftware"><RefreshCw class="h-4 w-4" /></UiButton>
        <UiButton variant="ghost" @click="showInstallSoftwareModal"><Plus class="h-4 w-4" />Install Software</UiButton>

        <div class="flex-1 min-w-0" />

        <q-input
          v-model="filter"
          outlined
          label="Search"
          dense
          clearable
          class="pr-2"
        >
          <template v-slot:prepend>
            <Search class="text-primary" />
          </template>
        </q-input>
        <export-table-btn :data="software" :columns="columns" />
      </template>

      <template v-slot:body-cell-uninstall="props">
        <td>
          <UiButton variant="default" size="sm" v-if="props.row.uninstall" @click="openUninstallSoftware(props.row)">Uninstall</UiButton>
        </td>
      </template>
    </q-table>
  </div>
</template>

<script>
// composition imports
import { ref, computed, watch, onMounted } from "vue";
import { useQuasar } from "quasar";
import {
  fetchAgentSoftware,
  refreshAgentSoftware,
  uninstallAgentSoftware,
} from "@/api/software";

// ui imports
import InstallSoftware from "@/components/software/InstallSoftware.vue";
import UninstallSoftware from "@/components/software/UninstallSoftware.vue";
import ExportTableBtn from "@/components/ui/ExportTableBtn.vue";
import { notifySuccess } from "@/utils/notify";
import { useClientsStore, useAgentsStore, useDashboardStore } from "@/stores";
import { Search } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

// static data
const columns = [
  {
    name: "name",
    align: "left",
    label: "Name",
    field: "name",
    sortable: true,
  },
  {
    name: "publisher",
    align: "left",
    label: "Publisher",
    field: "publisher",
    sortable: true,
  },
  {
    name: "install_date",
    align: "left",
    label: "Installed On",
    field: "install_date",
    sortable: false,
    format: (val) => {
      return val === "01/01/1" || val === "01-1-01" ? "" : val;
    },
  },
  {
    name: "size",
    align: "left",
    label: "Size",
    field: "size",
    sortable: false,
  },
  {
    name: "version",
    align: "left",
    label: "Version",
    field: "version",
    sortable: false,
  },
  {
    name: "uninstall",
    align: "left",
    label: "",
    field: "uninstall",
    sortable: false,
  },
];

export default {
  name: "SoftwareTab",
  components: {


    UiButton,

    Search,
    ExportTableBtn,
  },
  setup() {
    // setup quasar
    const $q = useQuasar();

    // setup vuex
    const selectedAgent = computed(() => useClientsStore().selectedRow);
    const tabHeight = computed(() => useDashboardStore().tabHeight);
    const agentPlatform = computed(() => useAgentsStore().agentPlatform);

    // software tab logic
    const software = ref([]);
    const loading = ref(false);
    const filter = ref("");
    const pagination = ref({
      rowsPerPage: 0,
      sortBy: "name",
      descending: false,
    });

    async function getSoftware() {
      loading.value = true;
      software.value = (await fetchAgentSoftware(selectedAgent.value)) || [];
      loading.value = false;
    }

    async function refreshSoftware() {
      loading.value = true;
      await refreshAgentSoftware(selectedAgent.value);
      await getSoftware();
      loading.value = false;
    }

    function showInstallSoftwareModal() {
      $q.dialog({
        component: InstallSoftware,
        componentProps: {
          agent_id: selectedAgent.value,
        },
      });
    }

    function openUninstallSoftware(software) {
      $q.dialog({
        component: UninstallSoftware,

        componentProps: {
          softwareName: software.name,
          initialUninstallString:
            software.uninstall +
            (software.uninstall.toLowerCase().includes("msiexec")
              ? " /qn /norestart"
              : ""),
        },
      }).onOk(async (data) => {
        try {
          loading.value = true;
          const ret = await uninstallAgentSoftware(selectedAgent.value, {
            name: software.name,
            command: data.uninstallString, // use user supplied value, not the one from db. to prevent db injection attack
            run_as_user: data.run_as_user,
            timeout: data.timeout,
          });
          notifySuccess(ret);
        } catch (e) {
          console.error(e);
        } finally {
          loading.value = false;
        }
      });
    }

    watch(selectedAgent, (newValue) => {
      if (newValue) {
        getSoftware();
      }
    });

    onMounted(() => {
      if (selectedAgent.value) getSoftware();
    });

    return {
      // reactive data
      software,
      loading,
      filter,
      pagination,
      selectedAgent,
      tabHeight,
      agentPlatform,

      // non-reactive data
      columns,

      // methods
      refreshSoftware,
      showInstallSoftwareModal,
      openUninstallSoftware,
    };
  },
};
</script>
