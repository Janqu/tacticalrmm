<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card class="q-dialog-plugin" style="width: 60vw">
      <q-bar>
        <UiButton variant="ghost" size="icon" aria-label="refresh" @click="getSites" class="q-mr-sm"><RefreshCw class="h-4 w-4" /></UiButton>Sites for {{ client.name }}
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <DataTable
        dense
        :rows="sites"
        :columns="columns"
        row-key="id"
        :page-size="0"
        :page-size-options="[0, 50, 100]"
        empty-message="No Sites"
        :loading="loading"
        sort-by="name"
        @row-dblclick="showEditSite"
      >
        <template v-slot:top>
          <UiButton variant="ghost" @click="showAddSite"><Plus class="h-4 w-4" />New</UiButton>
        </template>

        <!-- context menu -->
        <template #row-menu="{ row }">
          <q-menu context-menu>
            <q-list dense style="min-width: 200px">
              <q-item
                clickable
                v-close-popup
                @click="showEditSite(row)"
              >
                <q-item-section side>
                  <Pencil />
                </q-item-section>
                <q-item-section>Edit</q-item-section>
              </q-item>
              <q-item
                clickable
                v-close-popup
                @click="showSiteDeleteModal(row)"
              >
                <q-item-section side>
                  <Trash2 />
                </q-item-section>
                <q-item-section>Delete</q-item-section>
              </q-item>

              <q-separator></q-separator>

              <q-item clickable v-close-popup>
                <q-item-section>Close</q-item-section>
              </q-item>
            </q-list>
          </q-menu>
        </template>
        <!-- name -->
        <template #cell-name="{ row }">{{ row.name }}</template>
        <!-- agent count -->
        <template #cell-agent_count="{ row }">{{ row.agent_count }}</template>
      </DataTable>
    </Card>
  </q-dialog>
</template>

<script>
// composition imports
import { ref, onMounted } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useQuasar, useDialogPluginComponent } from "quasar";
import { fetchClient, removeSite } from "@/api/clients";
import { notifySuccess } from "@/utils/notify";

// ui imports
import SitesForm from "@/components/clients/SitesForm.vue";
import DeleteClient from "@/components/clients/DeleteClient.vue";
import Card from "@/components/ui/Card.vue";
import DataTable from "@/components/ui/DataTable.vue";
import { Pencil, Trash2 } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

// static data
const columns = [
  { name: "name", label: "Name", field: "name", align: "left" },
  {
    name: "agent_count",
    label: "Total Agents",
    field: "agent_count",
    align: "left",
  },
];

export default {
  components: {
    DataTable,
    UiButton,
    Trash2,
    Pencil,
    Card,
    Tooltip,
  },
  name: "SitesTable",
  emits: [...useDialogPluginComponent.emits],
  props: {
    client: !Object,
  },
  setup(props) {
    // setup quasar dialog
    const $q = useQuasar();
    const { dialogRef, onDialogHide } = useDialogPluginComponent();

    // sites table logic
    const sites = ref([]);
    const loading = ref(false);

    async function getSites() {
      loading.value = true;
      const client = await fetchClient(props.client.id);
      sites.value = client.sites;
      loading.value = false;
    }

    function showSiteDeleteModal(site) {
      // agents are still assigned to client. Need to open modal to select which site to move to
      if (site.agent_count > 0) {
        $q.dialog({
          component: DeleteClient,
          componentProps: {
            object: site,
            type: "site",
          },
        }).onOk(getSites);

        // can delete the client since there are no agents
      } else {
        $q.dialog({
          title: "Are you sure?",
          message: `Delete site: ${site.name}.`,
          cancel: true,
          ok: { label: "Delete", color: "negative" },
        }).onOk(async () => {
          loading.value = true;
          try {
            const result = await removeSite(site.id);
            notifySuccess(result);
            await getSites();
          } catch (e) {
            console.error(e);
          }
          loading.value = false;
        });
      }
    }

    function showEditSite(site) {
      $q.dialog({
        component: SitesForm,
        componentProps: {
          site: site,
        },
      }).onOk(getSites);
    }

    function showAddSite() {
      $q.dialog({
        component: SitesForm,
        componentProps: {
          client: props.client.id,
        },
      }).onOk(getSites);
    }

    onMounted(getSites);

    return {
      // reactive data
      sites,
      loading,

      // non-reactive data
      columns,

      // methods
      getSites,
      showSiteDeleteModal,
      showEditSite,
      showAddSite,

      // quasar dialog
      dialogRef,
      onDialogHide,
    };
  },
};
</script>
