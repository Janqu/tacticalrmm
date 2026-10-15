<!--
Copyright (c) 2023-present Amidaware Inc.
This file is subject to the EE License Agreement.
For details, see: https://license.tacticalrmm.com/ee
-->

<template>
  <q-dialog ref="dialogRef" maximized @hide="onDialogHide">
    <Card>
      <q-bar>
        <UiButton variant="ghost" size="icon" aria-label="refresh" class="q-mr-sm" @click="getReportHTMLTemplates"><RefreshCw class="h-4 w-4" /></UiButton>Base Templates
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup ><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <DataTable
        dense
        row-key="id"
        :rows="reportHTMLTemplates"
        :columns="columns"
        :loading="isLoading"
        :filter="search ?? ''"
        :page-size="0"
        :page-size-options="[0, 50, 100]"
        @row-dblclick="openEditHTMLTemplate"
      >
        <template #top>
          <div class="flex items-center justify-between gap-2 pb-2">
            <UiButton variant="ghost" @click="openNewHTMLTemplateForm"><Plus class="h-4 w-4" />New</UiButton>
            <div class="flex items-center gap-2">
              <Search class="h-4 w-4 text-primary" />
              <Input v-model="search" class="w-64" placeholder="Search" aria-label="Search HTML templates" />
            </div>
          </div>
        </template>

        <template #cell-name="{ row }">{{ row.name }}</template>

        <template #row-menu="{ row }">
          <q-menu context-menu>
            <q-list dense style="min-width: 200px">
              <q-item v-close-popup clickable @click="openEditHTMLTemplate(row)">
                <q-item-section>Edit</q-item-section>
              </q-item>

              <q-item v-close-popup clickable @click="cloneHTMLTemplate(row)">
                <q-item-section>Clone</q-item-section>
              </q-item>

              <q-item v-close-popup clickable @click="deleteHTMLTemplate(row)">
                <q-item-section>Delete</q-item-section>
              </q-item>

              <q-separator></q-separator>

              <q-item v-close-popup clickable>
                <q-item-section>Close</q-item-section>
              </q-item>
            </q-list>
          </q-menu>
        </template>
      </DataTable>
    </Card>
  </q-dialog>
</template>

<script setup lang="ts">
// composition imports
import { ref, onMounted } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useQuasar, useDialogPluginComponent, type QTableColumn } from "quasar";
import { useSharedReportHTMLTemplates } from "../api/reporting";

// ui imports
import ReportHTMLTemplateForm from "./ReportHTMLTemplateForm.vue";

// type imports
import type { ReportHTMLTemplate } from "../types/reporting";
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
];

// emits
defineEmits([...useDialogPluginComponent.emits]);

const { dialogRef, onDialogHide } = useDialogPluginComponent();
const $q = useQuasar();

// reports manager logic
const {
  reportHTMLTemplates,
  isLoading,
  getReportHTMLTemplates,
  deleteReportHTMLTemplate,
} = useSharedReportHTMLTemplates;
const search = ref("");

function openNewHTMLTemplateForm() {
  $q.dialog({
    component: ReportHTMLTemplateForm,
  });
}

function openEditHTMLTemplate(template: ReportHTMLTemplate) {
  $q.dialog({
    component: ReportHTMLTemplateForm,
    componentProps: {
      template,
    },
  });
}

function deleteHTMLTemplate(template: ReportHTMLTemplate) {
  $q.dialog({
    title: `Delete HTML Template: ${template.name}?`,
    message:
      "If this template is in use you will need to change it in every report template",
    cancel: true,
    ok: { label: "Delete", color: "negative" },
  }).onOk(() => {
    deleteReportHTMLTemplate(template.id);
  });
}

async function cloneHTMLTemplate(template: ReportHTMLTemplate) {
  $q.dialog({
    component: ReportHTMLTemplateForm,
    componentProps: {
      cloneTemplate: template,
    },
  });
}

onMounted(getReportHTMLTemplates);
</script>
