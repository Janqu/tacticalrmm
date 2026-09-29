<!--
Copyright (c) 2023-present Amidaware Inc.
This file is subject to the EE License Agreement.
For details, see: https://license.tacticalrmm.com/ee
-->

<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card>
      <q-bar>
        Import Report Template
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup ><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <CardHeader>
        <q-file
          v-model="file"
          dense
          filled
          label="Import File"
          style="width: 400px"
          accept=".json"
          hint="Only accepts exported report template json files"
        />
      </CardHeader>

      <CardFooter>
        <q-checkbox
          v-model="overwriteOnNameConflict"
          label="Overwrite if name exists"
        />
      </CardFooter>

      <CardFooter>
        <q-space />
        <UiButton variant="ghost" v-close-popup >Cancel</UiButton>
        <UiButton variant="ghost" :loading="isLoading" @click="submit">Import</UiButton>
      </CardFooter>
    </Card>
  </q-dialog>
</template>

<script setup lang="ts">
import { ref } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { until } from "@vueuse/shared";
import { useDialogPluginComponent } from "quasar";
import { useSharedReportTemplates } from "../api/reporting";
import { notifyError } from "@/utils/notify";
import Card from "@/components/ui/Card.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";

// emits
defineEmits([...useDialogPluginComponent.emits]);

const { isLoading, isError, importReport } = useSharedReportTemplates;

const { dialogRef, onDialogHide, onDialogOK } = useDialogPluginComponent();

const file = ref<File | null>(null);
const overwriteOnNameConflict = ref(false);

async function submit() {
  if (file.value) {
    importReport({
      overwrite: overwriteOnNameConflict.value,
      template: await file.value.text(),
    });

    // stops the dialog from closing when there is an error
    await until(isLoading).not.toBeTruthy();
    if (isError.value) return;

    onDialogOK();
  } else {
    notifyError("File is required");
  }
}
</script>
