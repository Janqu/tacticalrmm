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
      <q-table
        dense
        :table-class="{
          'table-bgcolor': !$q.dark.isActive,
          'table-bgcolor-dark': $q.dark.isActive,
        }"
        :style="{ 'max-height': `${$q.screen.height - 32}px` }"
        class="tbl-sticky"
        :rows="reportTemplates"
        :columns="columns"
        :loading="isLoading"
        :pagination="{ rowsPerPage: 0, sortBy: 'name', descending: false }"
        :filter="search"
        row-key="id"
        binary-state-sort
        virtual-scroll
        :rows-per-page-options="[0]"
      >
        <template #top>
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

        <template #body="props">
          <q-tr
            :props="props"
            class="cursor-pointer"
            @dblclick="openEditReportTemplateForm(props.row)"
          >
              <!-- Context Menu -->           <q-menu context-menu>
              <q-list dense style="min-width: 200px">
                <q-item
                  v-close-popup
                  clickable
                  @click="openEditReportTemplateForm(props.row)"
                >
                  <q-item-section>Edit</q-item-section>
                </q-item>

                <q-item
                  v-close-popup
                  clickable
                  @click="cloneTemplate(props.row)"
                >
                  <q-item-section>Clone</q-item-section>
                </q-item>

                <q-separator />

                <q-item
                  v-close-popup
                  clickable
                  @click="
                    openReport(props.row.id, 'pdf', props.row.depends_on, {})
                  "
                >
                  <q-item-section>Open PDF Report</q-item-section>
                </q-item>

                <q-item
                  v-close-popup
                  clickable
                  @click="
                    openReport(
                      props.row.id,
                      props.row.type !== 'plaintext' ? 'html' : 'plaintext',
                      props.row.depends_on,
                      {},
                    )
                  "
                >
                  <q-item-section
                    >Open
                    {{ props.row.type !== "plaintext" ? "HTML" : "Text" }}
                    Report</q-item-section
                  >
                </q-item>

                <q-separator />

                <q-item
                  v-close-popup
                  clickable
                  @click="downloadReport(props.row, 'pdf', {})"
                >
                  <q-item-section>Download PDF Report</q-item-section>
                </q-item>

                <q-item
                  v-close-popup
                  clickable
                  @click="
                    downloadReport(
                      props.row,
                      props.row.type !== 'plaintext' ? 'html' : 'plaintext',
                      {},
                    )
                  "
                >
                  <q-item-section
                    >Download
                    {{ props.row.type !== "plaintext" ? "HTML" : "Text" }}
                    Report</q-item-section
                  >
                </q-item>

                <q-separator />

                <q-item
                  v-close-popup
                  clickable
                  @click="scheduleReport(props.row)"
                >
                  <q-item-section>Schedule Report</q-item-section>
                </q-item>

                <q-item v-close-popup clickable @click="emailReport(props.row)">
                  <q-item-section>Email Report</q-item-section>
                </q-item>

                <q-separator />

                <q-item
                  v-close-popup
                  clickable
                  @click="exportReport(props.row.id)"
                >
                  <q-item-section>Export</q-item-section>
                </q-item>

                <q-separator />

                <q-item
                  v-close-popup
                  clickable
                  @click="deleteTemplate(props.row)"
                >
                  <q-item-section>Delete</q-item-section>
                </q-item>

                <q-separator />

                <q-item v-close-popup clickable>
                  <q-item-section>Close</q-item-section>
                </q-item>
              </q-list>
            </q-menu>

              <!-- rows -->           <td>{{ props.row.name }}</td>
            <td>{{ capitalize(props.row.type) }}</td>
            <td>
              {{
                props.row.depends_on.length > 0
                  ? props.row.depends_on.join(", ")
                  : ""
              }}
            </td>
          </q-tr>
        </template>
      </q-table>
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
import SharedTemplatesImport from "./SharedTemplatesImport.vue";
import ReportScheduleTable from "./ReportScheduleTable.vue";
import ReportHistoryTable from "./ReportHistoryTable.vue";
import ReportScheduleForm from "./ReportScheduleForm.vue";

// type imports
import type { ReportTemplate } from "../types/reporting";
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
    name: "type",
    label: "Template Type",
    field: "type",
    align: "left",
    sortable: true,
  },
  {
    name: "depends_on",
    label: "Template Dependencies",
    field: "depends_on",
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
  $q.dialog({
    component: ReportTemplateForm,
    componentProps: {
      templateType: templateType,
    },
  });
}

function openEditReportTemplateForm(template: ReportTemplate) {
  $q.dialog({
    component: ReportTemplateForm,
    componentProps: {
      reportTemplate: template,
      templateType: template.type,
    },
  });
}

function openReportAssets() {
  $q.dialog({
    component: ReportAssets,
  });
}

function openDataQueries() {
  $q.dialog({
    component: ReportDataQueryTable,
  });
}

function openHTMLTemplates() {
  $q.dialog({
    component: ReportHTMLTemplateTable,
  });
}

function openReportSchedules() {
  $q.dialog({
    component: ReportScheduleTable,
  });
}

function openReportHistory() {
  $q.dialog({
    component: ReportHistoryTable,
  });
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
  $q.dialog({
    component: ReportTemplateForm,
    componentProps: {
      cloneTemplate: template,
      templateType: template.type,
    },
  });
}

function importReportTemplate() {
  $q.dialog({
    component: ReportTemplateImport,
  });
}

function openSharedTemplates() {
  $q.dialog({
    component: SharedTemplatesImport,
  }).onDismiss(() => getReportTemplates());
}
</script>
