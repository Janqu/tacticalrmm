<!--
Copyright (c) 2023-present Amidaware Inc.
This file is subject to the EE License Agreement.
For details, see: https://license.tacticalrmm.com/ee
-->

<template>
  <q-dialog ref="dialogRef" maximized @hide="onDialogHide">
    <Card>
      <q-bar>
        <UiButton variant="ghost" size="icon" aria-label="refresh" class="q-mr-sm" @click="getReportTemplates()"><RefreshCw class="h-4 w-4" /></UiButton>Reports Manager
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup ><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <DataTable
        dense
        :rows="reportTemplates"
        :columns="columns"
        :loading="isLoading"
        :filter="search ?? ''"
        row-key="id"
        sort-by="name"
        :page-size="0"
        :page-size-options="[0, 50, 100]"
        @row-dblclick="openEditReportTemplateForm"
      >
        <template #top>
          <div class="flex items-center gap-2 pb-2">
            <q-btn-dropdown
              class="q-ml-sm"
              icon="add"
              label="Template"
              no-caps
              dense
              flat
            >
              <q-list dense>
                <q-item
                  v-close-popup
                  clickable
                  @click="openNewReportTemplateForm('markdown')"
                >
                  <q-item-section>
                    <q-item-label>Markdown Template</q-item-label>
                  </q-item-section>
                </q-item>

                <q-item
                  v-close-popup
                  clickable
                  @click="openNewReportTemplateForm('html')"
                >
                  <q-item-section>
                    <q-item-label>HTML Template</q-item-label>
                  </q-item-section>
                </q-item>

                <q-item
                  v-close-popup
                  clickable
                  @click="openNewReportTemplateForm('plaintext')"
                >
                  <q-item-section>
                    <q-item-label>Plain Text Template</q-item-label>
                  </q-item-section>
                </q-item>

                <q-separator />

                <q-item clickable v-close-popup @click="importReportTemplate">
                  <q-item-section>
                    <q-item-label>Import Report Template</q-item-label>
                  </q-item-section>
                </q-item>
              </q-list>
            </q-btn-dropdown>
            <UiButton variant="ghost" class="q-ml-sm" @click="openHTMLTemplates">Base Templates</UiButton>
            <UiButton variant="ghost" class="q-ml-sm" @click="openReportAssets">Report Assets</UiButton>
            <UiButton variant="ghost" class="q-ml-sm" @click="openDataQueries">Data Queries</UiButton>
            <UiButton variant="ghost" @click="openReportSchedules" class="q-ml-sm">Report Schedules</UiButton>
            <UiButton variant="ghost" @click="openReportHistory" class="q-ml-sm">Report Run History</UiButton>
            <UiButton variant="ghost" class="q-ml-sm" @click="openSharedTemplates">Shared Templates</UiButton>
            <div class="flex-1"></div>
            <Search class="h-4 w-4 text-primary" />
            <Input v-model="search" class="w-64" placeholder="Search" aria-label="Search" />
          </div>
        </template>

        <template #row-menu="{ row }">
          <q-menu context-menu>
            <q-list dense style="min-width: 200px">
              <q-item
                v-close-popup
                clickable
                @click="openEditReportTemplateForm(row)"
              >
                <q-item-section>Edit</q-item-section>
              </q-item>

              <q-item
                v-close-popup
                clickable
                @click="cloneTemplate(row)"
              >
                <q-item-section>Clone</q-item-section>
              </q-item>

              <q-separator />

              <q-item
                v-close-popup
                clickable
                @click="
                  openReport(row.id, 'pdf', row.depends_on, {})
                "
              >
                <q-item-section>Open PDF Report</q-item-section>
              </q-item>

              <q-item
                v-close-popup
                clickable
                @click="
                  openReport(
                    row.id,
                    row.type !== 'plaintext' ? 'html' : 'plaintext',
                    row.depends_on,
                    {},
                  )
                "
              >
                <q-item-section
                  >Open
                  {{ row.type !== "plaintext" ? "HTML" : "Text" }}
                  Report</q-item-section
                >
              </q-item>

              <q-separator />

              <q-item
                v-close-popup
                clickable
                @click="downloadReport(row, 'pdf', {})"
              >
                <q-item-section>Download PDF Report</q-item-section>
              </q-item>

              <q-item
                v-close-popup
                clickable
                @click="
                  downloadReport(
                    row,
                    row.type !== 'plaintext' ? 'html' : 'plaintext',
                    {},
                  )
                "
              >
                <q-item-section
                  >Download
                  {{ row.type !== "plaintext" ? "HTML" : "Text" }}
                  Report</q-item-section
                >
              </q-item>

              <q-separator />

              <q-item
                v-close-popup
                clickable
                @click="scheduleReport(row)"
              >
                <q-item-section>Schedule Report</q-item-section>
              </q-item>

              <q-item v-close-popup clickable @click="emailReport(row)">
                <q-item-section>Email Report</q-item-section>
              </q-item>

              <q-separator />

              <q-item
                v-close-popup
                clickable
                @click="exportReport(row.id)"
              >
                <q-item-section>Export</q-item-section>
              </q-item>

              <q-separator />

              <q-item
                v-close-popup
                clickable
                @click="deleteTemplate(row)"
              >
                <q-item-section>Delete</q-item-section>
              </q-item>

              <q-separator />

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
import { useSharedReportTemplates } from "../api/reporting";
import { capitalize } from "@/utils/format";

// ui imports
import ReportTemplateForm from "./ReportTemplateForm.vue";
import ReportAssets from "./ReportAssets.vue";
import ReportHTMLTemplateTable from "./ReportHTMLTemplateTable.vue";
import ReportDataQueryTable from "./ReportDataQueryTable.vue";
import ReportTemplateImport from "./ReportTemplateImport.vue";
import { openDialog } from "@/composables/dialog";
import SharedTemplatesImport from "./SharedTemplatesImport.vue";
import ReportScheduleTable from "./ReportScheduleTable.vue";
import ReportHistoryTable from "./ReportHistoryTable.vue";
import ReportScheduleForm from "./ReportScheduleForm.vue";

// type imports
import type { ReportTemplate } from "../types/reporting";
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
    name: "type",
    label: "Template Type",
    field: "type",
    align: "left",
    sortable: true,
    format: (val: string) => capitalize(val),
  },
  {
    name: "depends_on",
    label: "Template Dependencies",
    field: "depends_on",
    align: "left",
    sortable: true,
    format: (val: string[]) => (val.length > 0 ? val.join(", ") : ""),
  },
];

// emits
defineEmits([...useDialogPluginComponent.emits]);

const { dialogRef, onDialogHide } = useDialogPluginComponent();
const $q = useQuasar();

// reports manager logic
const {
  reportTemplates,
  isLoading,
  getReportTemplates,
  deleteReportTemplate,
  openReport,
  exportReport,
  downloadReport,
} = useSharedReportTemplates;

onMounted(getReportTemplates);
const search = ref("");

function openNewReportTemplateForm(templateType: string) {
  openDialog(ReportTemplateForm, {
    componentProps: {
      templateType: templateType,
    },
    maximized: true,
  });
}

function openEditReportTemplateForm(template: ReportTemplate) {
  openDialog(ReportTemplateForm, {
    componentProps: {
      reportTemplate: template,
      templateType: template.type,
    },
    maximized: true,
  });
}

function openReportAssets() {
  openDialog(ReportAssets, { maximized: true });
}

function openDataQueries() {
  openDialog(ReportDataQueryTable, { maximized: true });
}

function openHTMLTemplates() {
  openDialog(ReportHTMLTemplateTable, { maximized: true });
}

function openReportSchedules() {
  openDialog(ReportScheduleTable, { maximized: true });
}

function openReportHistory() {
  openDialog(ReportHistoryTable, { maximized: true });
}

function scheduleReport(template: ReportTemplate) {
  $q.dialog({
    component: ReportScheduleForm,
    componentProps: {
      reportTemplate: template.id,
    },
  });
}

function emailReport(template: ReportTemplate) {
  $q.dialog({
    component: ReportScheduleForm,
    componentProps: {
      reportTemplate: template.id,
      emailOnly: true,
    },
  });
}

function deleteTemplate(template: ReportTemplate) {
  $q.dialog({
    title: `Delete template: ${template.name}?`,
    cancel: true,
    ok: { label: "Delete", color: "negative" },
  }).onOk(() => {
    deleteReportTemplate(template.id);
  });
}

async function cloneTemplate(template: ReportTemplate) {
  openDialog(ReportTemplateForm, {
    componentProps: {
      cloneTemplate: template,
      templateType: template.type,
    },
    maximized: true,
  });
}

function importReportTemplate() {
  openDialog(ReportTemplateImport);
}

function openSharedTemplates() {
  openDialog(SharedTemplatesImport, { maximized: true }).onDismiss(() =>
    getReportTemplates(),
  );
}
</script>
