<!--
Copyright (c) 2023-present Amidaware Inc.
This file is subject to the EE License Agreement.
For details, see: https://license.tacticalrmm.com/ee
-->

<template>
  <q-dialog ref="dialogRef" maximized @hide="onDialogHide">
    <Card>
      <q-bar>
        Shared Templates
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup ><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <DataTable
        dense
        :rows="sharedTemplates"
        :columns="columns"
        :loading="isLoading"
        sort-by="name"
        :filter="search ?? ''"
        selection="multiple"
        v-model:selected="selected"
        row-key="name"
        :page-size="0"
        :page-size-options="[0, 50, 100]"
      >
        <template #top>
          <div class="flex items-center gap-2 pb-2">
            <UiButton variant="ghost" class="q-ml-sm" :disable="selected.length === 0 || isLoading" @click="importTemplates"><FileInput class="h-4 w-4" />Import</UiButton>
            <q-checkbox
              class="q-ml-sm"
              dense
              label="Overwrite if name conflicts"
              v-model="overwrite"
            />
            <div class="flex-1"></div>
            <Search class="h-4 w-4 text-primary" />
            <Input v-model="search" class="w-64" placeholder="Search" aria-label="Search" />
          </div>
        </template>
      </DataTable>
    </Card>
  </q-dialog>
</template>

<script setup lang="ts">
// composition imports
import { ref, onMounted } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { until } from "@vueuse/shared";
import { useDialogPluginComponent, type QTableColumn } from "quasar";
import { useSharedReportTemplates } from "../api/reporting";
import { truncateText } from "@/utils/format";
import Card from "@/components/ui/Card.vue";
import DataTable from "@/components/ui/DataTable.vue";
import Input from "@/components/ui/Input.vue";
import { Search } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

const columns: QTableColumn[] = [
  {
    name: "name",
    label: "Name",
    field: "name",
    align: "left",
    sortable: true,
  },
  {
    name: "url",
    label: "Download Url",
    field: "url",
    align: "left",
    sortable: true,
    format: (val) => truncateText(val, 90),
  },
];

// emits
defineEmits([...useDialogPluginComponent.emits]);

const { dialogRef, onDialogHide } = useDialogPluginComponent();

// shared templates import logic
const {
  isLoading,
  isError,
  sharedTemplates,
  importSharedTemplates,
  getSharedTemplates,
} = useSharedReportTemplates;

const search = ref("");
const selected = ref([]);
const overwrite = ref(false);

async function importTemplates() {
  importSharedTemplates({
    templates: selected.value,
    overwrite: overwrite.value,
  });

  // stops the dialog from closing when there is an error
  await until(isLoading).not.toBeTruthy();
  if (isError.value) return;

  selected.value = [];
}

onMounted(getSharedTemplates);
</script>
