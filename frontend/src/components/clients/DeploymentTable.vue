<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card style="min-width: 70vw; height: 70vh">
      <q-bar>
        <UiButton variant="ghost" size="icon" aria-label="refresh" @click="getDeployments" class="q-mr-sm"><RefreshCw class="h-4 w-4" /></UiButton>
        Manage Deployments
        <q-space />
        <Tooltip>
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <DataTable
        dense
        :rows="deployments"
        :columns="columns"
        row-key="id"
        :page-size="0"
        :page-size-options="[0, 50, 100]"
        empty-message="No Deployments"
        :loading="loading"
        sort-by="id"
        descending
        @row-dblclick="copyLink"
      >
        <template #top>
          <UiButton variant="ghost" @click="showAddDeployment"><Plus class="h-4 w-4" />New</UiButton>
        </template>

        <template #row-menu="{ row }">
          <q-menu context-menu auto-close>
            <q-list dense style="min-width: 200px">
              <q-item clickable @click="deleteDeployment(row)">
                <q-item-section side>
                  <Trash2 />
                </q-item-section>
                <q-item-section>Delete</q-item-section>
              </q-item>
              <q-separator />
              <q-item clickable>
                <q-item-section>Close</q-item-section>
              </q-item>
            </q-list>
          </q-menu>
        </template>
        <template #cell-expiry="{ row }">{{ formatDate(row.expiry) }}</template>
        <template #cell-created="{ row }">{{ formatDate(row.created) }}</template>
        <template #cell-flags="{ row }">
          <q-badge color="grey-8" label="View Flags" />
          <q-tooltip style="font-size: 12px">{{ row.install_flags }}</q-tooltip>
        </template>
        <template #cell-link="{ row }">
          <UiButton variant="ghost" size="sm" @click="copyLink(row)"><Copy class="h-4 w-4" />Copy</UiButton>
        </template>
      </DataTable>
    </Card>
  </q-dialog>
</template>

<script>
// composition imports
import { ref, computed, onMounted } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useQuasar, useDialogPluginComponent, copyToClipboard } from "quasar";
import { fetchDeployments, removeDeployment } from "@/api/clients";
import { notifySuccess } from "@/utils/notify";
import { getBaseUrl } from "@/boot/axios";

// ui imports
import NewDeployment from "@/components/clients/NewDeployment.vue";
import { useConfigStore } from "@/stores";
import Card from "@/components/ui/Card.vue";
import DataTable from "@/components/ui/DataTable.vue";
import { Trash2 } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

// static data
const columns = [
  {
    name: "client",
    label: "Client",
    field: "client_name",
    align: "left",
    sortable: true,
  },
  {
    name: "site",
    label: "Site",
    field: "site_name",
    align: "left",
    sortable: true,
  },
  {
    name: "mon_type",
    label: "Type",
    field: "mon_type",
    align: "left",
    sortable: true,
  },
  {
    name: "goarch",
    label: "Arch",
    field: "goarch",
    align: "left",
    sortable: true,
  },
  {
    name: "expiry",
    label: "Expiry",
    field: "expiry",
    align: "left",
    sortable: true,
  },
  {
    name: "created",
    label: "Created",
    field: "created",
    align: "left",
    sortable: true,
  },
  { name: "flags", label: "Flags", field: "install_flags", align: "left" },
  { name: "link", label: "Download Link", align: "left" },
];

export default {
  components: {
    DataTable,
    UiButton,

 Trash2,
 Card, Tooltip },
  name: "DeploymentTable",
  emits: [...useDialogPluginComponent.emits],
  setup() {
    // quasar dialog setup
    const { dialogRef, onDialogHide } = useDialogPluginComponent();
    const $q = useQuasar();

    // setup vuex
    const formatDate = computed(() => useConfigStore().formatDate);

    // deployment logic
    const deployments = ref([]);
    const loading = ref(false);

    async function getDeployments() {
      loading.value = true;
      deployments.value = await fetchDeployments();
      loading.value = false;
    }

    function deleteDeployment(deployment) {
      $q.dialog({
        title: "Delete deployment?",
        cancel: true,
        ok: { label: "Delete", color: "negative" },
      }).onOk(async () => {
        loading.value = true;
        try {
          const result = await removeDeployment(deployment.id);
          notifySuccess(result);
          await getDeployments();
        } catch (e) {
          console.error(e);
        }
        loading.value = false;
      });
    }

    function copyLink(deployment) {
      const api = getBaseUrl();
      copyToClipboard(`${api}/clients/${deployment.uid}/deploy/`).then(() => {
        notifySuccess("Link copied to clipboard", 1500);
      });
    }

    function showAddDeployment() {
      $q.dialog({
        component: NewDeployment,
      }).onOk(getDeployments);
    }

    onMounted(getDeployments);

    return {
      // reactive data
      deployments,
      loading,

      // non-reactive data
      columns,

      // mehtods
      getDeployments,
      deleteDeployment,
      showAddDeployment,
      copyLink,
      formatDate,

      // quasar dialog
      dialogRef,
      onDialogHide,
    };
  },
};
</script>
