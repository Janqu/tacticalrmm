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
      <q-table
        dense
        :table-class="{
          'table-bgcolor': !$q.dark.isActive,
          'table-bgcolor-dark': $q.dark.isActive,
        }"
        :style="{ 'max-height': `${$q.screen.height - 32}px` }"
        class="tbl-sticky"
        :rows="sharedTemplates"
        :columns="columns"
        :loading="isLoading"
        :pagination="{ rowsPerPage: 0, sortBy: 'name', descending: false }"
        :filter="search"
        selection="multiple"
        v-model:selected="selected"
        row-key="name"
        binary-state-sort
        virtual-scroll
        :rows-per-page-options="[0]"
      >
        <template #top>
          <UiButton variant="ghost" class="q-ml-sm" :disable="selected.length === 0 || isLoading" @click="importTemplates"><FileInput class="h-4 w-4" />Import</UiButton>
          <q-checkbox
            class="q-ml-sm"
            dense
            label="Overwrite if name conflicts"
            v-model="overwrite"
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
            <template #prepend>
              <Search class="text-primary" />
            </template>
          </q-input>
        </template>
      </q-table>
    </Card>
  </q-dialog>
</template>

<script setup lang="ts">
// composition imports
import { ref, onMounted } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { until } from "@vueuse/shared";
import { useQuasar, useDialogPluginComponent, type QTableColumn } from "quasar";
import { useSharedReportTemplates } from "../api/reporting";
import { truncateText } from "@/utils/format";
import Card from "@/components/ui/Card.vue";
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
const $q = useQuasar();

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
