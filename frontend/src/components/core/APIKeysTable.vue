<template>
  <div>
    <div class="row">
      <div class="text-subtitle2">API Keys</div>
      <q-space />
      <UiButton variant="default" size="sm" text-color="black" @click="addAPIKey"><Plus class="h-4 w-4" />Add key</UiButton>
    </div>
    <q-separator />
    <DataTable
      dense
      :rows="keys"
      :columns="columns"
      row-key="id"
      hide-pagination
      :page-size="0"
      :page-size-options="[0, 50, 100]"
      empty-message="No API tokens added yet"
      sort-by="name"
      descending
      @row-dblclick="editAPIKey"
    >
      <!-- context menu -->
      <template #row-menu="{ row }">
        <q-menu context-menu>
          <q-list dense style="min-width: 200px">
            <q-item clickable v-close-popup @click="editAPIKey(row)">
              <q-item-section side>
                <Pencil />
              </q-item-section>
              <q-item-section>Edit</q-item-section>
            </q-item>
            <q-item clickable v-close-popup @click="deleteAPIKey(row)">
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
      <!-- expiration -->
      <template #cell-expiration="{ row }">{{ formatDate(row.expiration) }}</template>
      <!-- created time -->
      <template #cell-created_time="{ row }">{{ formatDate(row.created_time) }}</template>
      <template #cell-actions="{ row }">
        <Tooltip :content="&quot;Copy API Key to clipboard&quot;">
          <template #trigger>
          <Copy class="h-4 w-4" @click="copyKeyToClipboard(row.key)" />
          </template>
        </Tooltip>
      </template>
    </DataTable>
  </div>
</template>

<script>
// composition imports
import { ref, computed, onMounted } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { fetchAPIKeys, removeAPIKey } from "@/api/accounts";
import { useQuasar, copyToClipboard } from "quasar";
import { notifySuccess, notifyError } from "@/utils/notify";
import APIKeysForm from "@/components/core/APIKeysForm.vue";
import { useConfigStore } from "@/stores";
import DataTable from "@/components/ui/DataTable.vue";
import { Pencil, Trash2, Copy } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

const columns = [
  {
    name: "name",
    label: "Name",
    field: "name",
    align: "left",
    sortable: true,
  },
  {
    name: "username",
    label: "User",
    field: "username",
    align: "left",
    sortable: true,
  },
  {
    name: "expiration",
    label: "Expiration",
    field: "expiration",
    align: "left",
    sortable: true,
  },
  {
    name: "created_time",
    label: "Created",
    field: "created_time",
    align: "left",
    sortable: true,
  },
  {
    name: "actions",
    label: "",
    field: "actions",
  },
];
export default {
  components: {
    DataTable,

 UiButton,


 Copy,

 Trash2,
 Pencil, Tooltip },
  name: "APIKeysTable",
  setup() {
    // setup quasar
    const $q = useQuasar();

    // setup vuex
    const formatDate = computed(() => useConfigStore().formatDate);

    // setup api keys logic
    const keys = ref([]);
    const loading = ref(false);

    function copyKeyToClipboard(apikey) {
      copyToClipboard(apikey)
        .then(() => {
          notifySuccess("Key was copied to clipboard!");
        })
        .catch(() => {
          notifyError("Unable to copy to clipboard!");
        });
    }

    // api functions
    async function getAPIKeys() {
      loading.value = true;
      keys.value = await fetchAPIKeys();
      loading.value = false;
    }

    async function deleteAPIKey(key) {
      $q.dialog({
        title: `Delete API key: ${key.name}?`,
        cancel: true,
        ok: { label: "Delete", color: "negative" },
      }).onOk(async () => {
        loading.value = true;
        try {
          const result = await removeAPIKey(key.id);
          notifySuccess(result);
          getAPIKeys();
          loading.value = false;
        } catch (e) {
          console.error(e);
          loading.value = false;
        }
      });
    }

    // quasar dialog functions
    function editAPIKey(key) {
      $q.dialog({
        component: APIKeysForm,
        componentProps: {
          APIKey: key,
        },
      }).onOk(() => getAPIKeys());
    }

    function addAPIKey() {
      $q.dialog({
        component: APIKeysForm,
      }).onOk(() => getAPIKeys());
    }

    // component lifecycle hooks
    onMounted(getAPIKeys);
    return {
      // reactive data
      keys,
      loading,

      // non-reactive data
      columns,

      //methods
      getAPIKeys,
      deleteAPIKey,
      copyKeyToClipboard,
      formatDate,

      //dialogs
      editAPIKey,
      addAPIKey,
    };
  },
};
</script>
