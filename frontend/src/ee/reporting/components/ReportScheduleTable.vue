<!--
Copyright (c) 2023-present Amidaware Inc.
This file is subject to the EE License Agreement.
For details, see: https://license.tacticalrmm.com/ee
-->

<template>
  <q-dialog ref="dialogRef" maximized @hide="onDialogHide">
    <Card>
      <q-bar>
        <UiButton variant="ghost" size="icon" aria-label="refresh" class="q-mr-sm" @click="getReportSchedules"><RefreshCw class="h-4 w-4" /></UiButton>Report Schedules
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
        :rows="reportSchedules"
        :columns="columns"
        :loading="isLoading"
        :filter="search ?? ''"
        sort-by="report_template"
        :page-size="0"
        :page-size-options="[0, 50, 100]"
        class="px-3 pb-3"
        empty-message="Keine Versandpläne"
        @row-dblclick="openEditSchedule"
      >
        <template #top>
          <div class="flex items-center gap-2 px-3 pt-3">
            <UiButton variant="ghost" @click="openNewScheduleForm"><Plus class="h-4 w-4" />New</UiButton>
            <div class="flex-1"></div>
            <Search class="h-4 w-4 text-primary" />
            <Input v-model="search" class="w-64" placeholder="Search" aria-label="Versandpläne durchsuchen" />
          </div>
        </template>
        <template #row-menu="{ row }">
          <q-menu context-menu>
              <q-list dense style="min-width: 200px">
                <q-item v-close-popup clickable @click="runSchedule(row)">
                  <q-item-section>Run Scheduled Report</q-item-section>
                </q-item>

                <q-separator />

                <q-item
                  v-close-popup
                  clickable
                  @click="openEditSchedule(row)"
                >
                  <q-item-section>Edit</q-item-section>
                </q-item>

                <q-item
                  v-close-popup
                  clickable
                  @click="openCloneSchedule(row)"
                >
                  <q-item-section>Clone</q-item-section>
                </q-item>

                <q-item
                  v-close-popup
                  clickable
                  @click="deleteSchedule(row)"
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
import { ref, onMounted } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useQuasar, useDialogPluginComponent } from "quasar";
import { formatDate, capitalize } from "@/utils/format";
import { useSharedReportSchedules } from "../api/reporting";
import ReportScheduleForm from "./ReportScheduleForm.vue";
import type { ReportSchedule } from "../types/reporting";
import Card from "@/components/ui/Card.vue";
import DataTable from "@/components/ui/DataTable.vue";
import Input from "@/components/ui/Input.vue";
import { Search } from "lucide-vue-next"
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
    name: "enabled",
    label: "Enabled",
    field: "enabled",
    align: "left",
    sortable: true,
    format: (val: boolean) => (val ? "Yes" : "No"),
  },
  {
    name: "report_template_name",
    label: "Template",
    field: "report_template_name",
    align: "left",
    sortable: true,
  },
  {
    name: "format",
    label: "Format",
    field: "format",
    align: "left",
    sortable: true,
    format: (val: string) => capitalize(val),
  },
  {
    name: "schedule_name",
    label: "Schedule",
    field: "schedule_name",
    align: "left",
    sortable: true,
  },
  {
    name: "email_recipients",
    label: "Recipients",
    field: "email_recipients",
    align: "left",
    sortable: false,
    format: (val: string[]) => val.join(", "),
  },
  {
    name: "send_report_email",
    label: "Send Email",
    field: "send_report_email",
    align: "center",
    sortable: true,
    format: (val: boolean) => (val ? "Yes" : "No"),
  },
  {
    name: "last_run",
    label: "Last Run",
    field: "last_run",
    align: "center",
    sortable: true,
    format: (val: string) => (val ? formatDate(val) : "Never"),
  },
];

// emits
defineEmits([...useDialogPluginComponent.emits]);

const { dialogRef, onDialogHide } = useDialogPluginComponent();
const $q = useQuasar();

const {
  reportSchedules,
  isLoading,
  getReportSchedules,
  runReportSchedule,
  deleteReportSchedule,
} = useSharedReportSchedules;

const search = ref("");

function openNewScheduleForm() {
  $q.dialog({
    component: ReportScheduleForm,
  });
}

function openEditSchedule(schedule: ReportSchedule) {
  $q.dialog({
    component: ReportScheduleForm,
    componentProps: { schedule },
  });
}

function openCloneSchedule(schedule: ReportSchedule) {
  $q.dialog({
    component: ReportScheduleForm,
    componentProps: {
      schedule: { ...schedule, name: `${schedule.name} Copy` },
      clone: true,
    },
  });
}

function runSchedule(schedule: ReportSchedule) {
  runReportSchedule(schedule.id);
}

function deleteSchedule(schedule: ReportSchedule) {
  $q.dialog({
    title: `Delete Schedule ${schedule.name}?`,
    message: "This action cannot be undone.",
    cancel: true,
    color: "primary",
    ok: { label: "Delete", color: "negative" },
  }).onOk(() => {
    deleteReportSchedule(schedule.id);
  });
}

onMounted(getReportSchedules);
</script>
