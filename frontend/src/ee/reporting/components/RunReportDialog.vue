<!--
Copyright (c) 2023-present Amidaware Inc.
This file is subject to the EE License Agreement.
For details, see: https://license.tacticalrmm.com/ee
-->

<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card style="width: 400px">
      <q-bar>
        {{ download ? "Download" : "Run" }} {{ capitalize(type) }} Report
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup ><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>

      <CardHeader v-if="reportTemplates.length === 0">
        There are no report templates that depend on {{ capitalize(type) }}. You
        must select a dependency in the Report Template of type {{ type }} using
        the dependencies dropdown.
      </CardHeader>
      <div v-else>
        <CardContent>
          <tactical-dropdown
            v-model="reportTemplate"
            :options="reportTemplateOptions"
            label="Report Template"
            outlined
            mapOptions
            filterable
          />
        </CardContent>

        <CardFooter>
          <q-option-group
            v-model="reportFormat"
            :options="reportFormatOptions"
            inline
          />
        </CardFooter>

        <CardFooter class="justify-end">
          <UiButton variant="ghost" v-close-popup >Cancel</UiButton>
          <UiButton variant="ghost" :loading="isLoading" :disable="!reportTemplate" @click="submit">Run Report</UiButton>
        </CardFooter>
      </div>
    </Card>
  </q-dialog>
</template>

<script setup lang="ts">
// composition imports
import { ref, computed, onBeforeMount } from "vue";
import { useDialogPluginComponent } from "quasar";
import { capitalize } from "@/utils/format";
import { useSharedReportTemplates } from "../api/reporting";
import { notifyError } from "@/utils/notify";

// ui imports
import TacticalDropdown from "@/components/ui/TacticalDropdown.vue";
import Tooltip from "@/components/ui/Tooltip.vue";

// types
import { type ReportFormat } from "../types/reporting";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";

// emits
defineEmits([...useDialogPluginComponent.emits]);

// props
const props = defineProps<{
  id: string | number;
  type: "client" | "site" | "agent";
  download: boolean;
}>();

// quasar dialog setup
const { dialogRef, onDialogHide, onDialogOK } = useDialogPluginComponent();

const {
  reportTemplates,
  isLoading,
  getReportTemplates,
  openReport,
  downloadReport,
} = useSharedReportTemplates;

// run report logic
const reportTemplate = ref<number | null>(null);
const reportFormat = ref<ReportFormat>("pdf");

const reportTemplateOptions = computed(() =>
  reportTemplates.value.map((template) => ({
    label: template.name,
    value: template.id,
  })),
);

const selectedTemplate = computed(() => {
  return reportTemplates.value.find(
    (template) => template.id === reportTemplate.value,
  );
});

const reportFormatOptions = computed(() => {
  if (selectedTemplate.value) {
    if (selectedTemplate.value.type !== "plaintext")
      return [
        { label: "PDF", value: "pdf" },
        { label: "HTML", value: "html" },
      ];
    else
      return [
        { label: "PDF", value: "pdf" },
        { label: "Text", value: "plaintext" },
      ];
  } else return [];
});

async function submit() {
  if (reportTemplate.value === null) {
    notifyError("Report Template is required.");
    return;
  }

  if (selectedTemplate.value && selectedTemplate.value.depends_on) {
    if (!props.download)
      openReport(
        reportTemplate.value,
        reportFormat.value,
        selectedTemplate.value.depends_on,
        {
          [props.type]: props.id,
        },
      );
    else
      downloadReport(selectedTemplate.value, reportFormat.value, {
        [props.type]: props.id,
      });
  }

  onDialogOK();
}

onBeforeMount(() => getReportTemplates([props.type]));
</script>
