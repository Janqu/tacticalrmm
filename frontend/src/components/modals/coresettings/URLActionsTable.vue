<template>
  <div>
    <div class="row">
      <div class="text-subtitle2">
        {{
          props.type === "web"
            ? "URL Actions"
            : "Web Hooks for Alert Failure/Resolved Actions"
        }}
      </div>
      <div class="flex-1 min-w-0" />
      <q-btn
        size="sm"
        color="grey-5"
        icon="fas fa-plus"
        text-color="black"
        :label="`Add ${props.type === 'web' ? 'URL Action' : 'Web Hook'}`"
        @click="addURLAction"
      />
    </div>
    <Separator />
    <DataTable
      dense
      row-key="id"
      :rows="actions"
      :columns="columns"
      hide-pagination
      :page-size="0"
      :page-size-options="[0, 50, 100]"
      :empty-message="`No ${props.type === 'web' ? 'URL Actions' : 'Web Hooks'} added yet`"
      :loading="loading"
      @row-dblclick="editURLAction"
    >
      <template #cell-name="{ row }">{{ truncateText(row.name, 30) }}</template>
      <template #cell-desc="{ row }">{{ truncateText(row.desc, 20) }}</template>
      <template #cell-pattern="{ row }">{{ truncateText(row.pattern, 20) }}</template>

      <template #row-menu="{ row }">
        <q-menu context-menu>
          <q-list dense style="min-width: 200px">
            <q-item clickable v-close-popup @click="editURLAction(row)">
              <q-item-section side>
                <Pencil />
              </q-item-section>
              <q-item-section>Edit</q-item-section>
            </q-item>
            <q-item clickable v-close-popup @click="deleteURLAction(row)">
              <q-item-section side>
                <Trash2 />
              </q-item-section>
              <q-item-section>Delete</q-item-section>
            </q-item>

            <Separator />

            <q-item clickable v-close-popup>
              <q-item-section>Close</q-item-section>
            </q-item>
          </q-list>
        </q-menu>
      </template>
    </DataTable>
  </div>
</template>

<script setup lang="ts">
// composition imports
import { ref, onMounted } from "vue";
import { QTableColumn, useQuasar } from "quasar";
import { openDialog } from "@/composables/dialog";
import { fetchURLActions, removeURLAction } from "@/api/core";
import { notifySuccess } from "@/utils/notify";
import { truncateText } from "@/utils/format";

// ui imports
import URLActionsForm from "@/components/modals/coresettings/URLActionsForm.vue";

// types
import { type URLActionType, type URLAction } from "@/types/core/urlactions";
import Separator from "@/components/ui/Separator.vue";
import DataTable from "@/components/ui/DataTable.vue";
import { Pencil, Trash2 } from "lucide-vue-next";

// define props
const props = defineProps<{ type: URLActionType }>();

// setup quasar
const $q = useQuasar();

const loading = ref(false);

const actions = ref([] as URLAction[]);

const columns: QTableColumn[] = [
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
    field: "desc",
    align: "left",
    sortable: true,
  },
  {
    name: "pattern",
    label: "URL Pattern",
    field: "pattern",
    align: "left",
    sortable: true,
  },
];

async function getURLActions() {
  $q.loading.show();
  try {
    const result = await fetchURLActions();
    actions.value = result.filter(
      (action) => action.action_type === props.type,
    );
  } catch (e) {
    console.error(e);
  }

  $q.loading.hide();
}

function addURLAction() {
  openDialog(URLActionsForm, {
    componentProps: {
      type: props.type,
    },
  }).onOk(getURLActions);
}

function editURLAction(action: URLAction) {
  openDialog(URLActionsForm, {
    componentProps: {
      type: props.type,
      action: action,
    },
  }).onOk(getURLActions);
}

function deleteURLAction(action: URLAction) {
  $q.dialog({
    title: `Delete URL Action: ${action.name}?`,
    cancel: true,
    ok: { label: "Delete", color: "negative" },
  }).onOk(async () => {
    loading.value = true;
    try {
      await removeURLAction(action.id);
      await getURLActions();
      notifySuccess(`URL Action: ${action.name} was deleted!`);
    } catch (e) {
      console.error(e);
    }
    loading.value = false;
  });
}
onMounted(getURLActions);
</script>
