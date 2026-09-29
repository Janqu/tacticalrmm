<!--
Copyright (c) 2023-present Amidaware Inc.
This file is subject to the EE License Agreement.
For details, see: https://license.tacticalrmm.com/ee
-->

<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card style="width: 400px">
      <q-bar>
        Data Query Select
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup ><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <CardContent>
        <tactical-dropdown
          v-model="selectedQuery"
          :options="queryOptions"
          label="Data Queries"
          outlined
        />
      </CardContent>
      <CardFooter>
        <q-space />
        <UiButton variant="ghost" v-close-popup>Cancel</UiButton>
        <UiButton variant="ghost" :loading="loading" @click="submit">Select</UiButton>
      </CardFooter>
    </Card>
  </q-dialog>
</template>

<script setup lang="ts">
// composition imports
import { ref, computed, onMounted } from "vue";
import { useDialogPluginComponent } from "quasar";
import { useSharedReportDataQueries } from "../api/reporting";
import { notifyError } from "@/utils/notify";

// ui imports
import TacticalDropdown from "@/components/ui/TacticalDropdown.vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import UiButton from "@/components/ui/Button.vue";

// emits
defineEmits([...useDialogPluginComponent.emits]);

// eslint-disable-next-line @typescript-eslint/no-explicit-any
const props = defineProps<{ dataSources?: any }>();

// quasar dialog setup
const { dialogRef, onDialogHide, onDialogOK } = useDialogPluginComponent();

const { reportDataQueries, getReportDataQueries } = useSharedReportDataQueries;

const selectedQuery = ref<string | null>(null);
const loading = ref(false);

const queryOptions = computed(() => {
  if (props.dataSources === undefined)
    return reportDataQueries.value.map((query) => query.name);
  else return Object.keys(props.dataSources);
});

function submit() {
  if (selectedQuery.value === null)
    notifyError("Select a query from the dropdown");
  else {
    let dataQuery;
    if (props.dataSources === undefined) {
      dataQuery = reportDataQueries.value.find(
        (query) => query.name === selectedQuery.value,
      );
    } else {
      dataQuery = {
        id: 0,
        name: selectedQuery.value,
        json_query: props.dataSources[selectedQuery.value],
      };
    }
    onDialogOK(dataQuery);
  }
}

onMounted(() => {
  if (props.dataSources === undefined) {
    getReportDataQueries();
  }
});
</script>
