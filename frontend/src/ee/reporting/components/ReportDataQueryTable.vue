<!--
Copyright (c) 2023-present Amidaware Inc.
This file is subject to the EE License Agreement.
For details, see: https://license.tacticalrmm.com/ee
-->

<template>
  <q-dialog ref="dialogRef" maximized @hide="onDialogHide">
    <Card>
      <q-bar>
        <UiButton variant="ghost" size="icon" aria-label="refresh" class="q-mr-sm" @click="getReportDataQueries"><RefreshCw class="h-4 w-4" /></UiButton>Data Queries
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
        :style="{ 'max-height': `${$q.screen.height - 24}px` }"
        class="tbl-sticky"
        :rows="reportDataQueries"
        :columns="columns"
        :loading="isLoading"
        :pagination="{ rowsPerPage: 0, sortBy: 'favorite', descending: true }"
        :filter="search"
        row-key="id"
        binary-state-sort
        virtual-scroll
        :rows-per-page-options="[0]"
      >
        <template #top>
          <UiButton variant="ghost" class="q-ml-sm" @click="openNewDataQueryForm"><Plus class="h-4 w-4" />New</UiButton>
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
            @dblclick="openEditDataQuery(props.row)"
          >
              <!-- Context Menu -->           <q-menu context-menu>
              <q-list dense style="min-width: 200px">
                <q-item v-close-popup clickable @click="cloneQuery(props.row)">
                  <q-item-section>Clone</q-item-section>
                </q-item>

                <q-item
                  v-close-popup
                  clickable
                  @click="openEditDataQuery(props.row)"
                >
                  <q-item-section>Edit</q-item-section>
                </q-item>

                <q-item
                  v-close-popup
                  clickable
                  @click="deleteDataQuery(props.row)"
                >
                  <q-item-section>Delete</q-item-section>
                </q-item>

                <q-separator></q-separator>

                <q-item v-close-popup clickable>
                  <q-item-section>Close</q-item-section>
                </q-item>
              </q-list>
            </q-menu>

              <!-- rows -->           <td>{{ props.row.name }}</td>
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
import { useSharedReportDataQueries } from "../api/reporting";

// ui imports
import ReportDataQueryForm from "./ReportDataQueryForm.vue";

// type imports
import type { ReportDataQuery } from "../types/reporting";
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
];

// emits
defineEmits([...useDialogPluginComponent.emits]);

const { dialogRef, onDialogHide } = useDialogPluginComponent();
const $q = useQuasar();

// reports manager logic
const {
  reportDataQueries,
  isLoading,
  getReportDataQueries,
  deleteReportDataQuery,
} = useSharedReportDataQueries;
const search = ref("");

function openNewDataQueryForm() {
  $q.dialog({
    component: ReportDataQueryForm,
  });
}

function openEditDataQuery(dataQuery: ReportDataQuery) {
  $q.dialog({
    component: ReportDataQueryForm,
    componentProps: {
      dataQuery,
    },
  });
}

function deleteDataQuery(dataQuery: ReportDataQuery) {
  $q.dialog({
    title: `Delete Data Query: ${dataQuery.name}?`,
    message:
      "If this query is in use you will need to change it in every report template",
    cancel: true,
    ok: { label: "Delete", color: "negative" },
  }).onOk(() => {
    deleteReportDataQuery(dataQuery.id);
  });
}

async function cloneQuery(dataQuery: ReportDataQuery) {
  // TODO: fill out function
  console.log(dataQuery);
}

onMounted(getReportDataQueries);
</script>
