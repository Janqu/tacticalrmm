<!--
Copyright (c) 2023-present Amidaware Inc.
This file is subject to the EE License Agreement.
For details, see: https://license.tacticalrmm.com/ee
-->

<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide" persistent>
    <Card class="q-dialog-plugin" style="width: 90vw; max-width: 600px">
      <q-bar>
        Customize Email Options
        <q-space />
        <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
      </q-bar>

      <CardHeader class="q-pa-md">
        <q-input
          v-model="localEmailSettings.subject"
          label="Subject"
          dense
          filled
          hint="Default if left blank: 'Scheduled Report: <report name>'"
        />
      </CardHeader>

      <CardContent class="q-pa-md">
        <q-input
          v-model="localEmailSettings.body"
          type="textarea"
          label="Body"
          dense
          filled
          hint="Default if blank: 'Your report is attached.'"
        />
      </CardContent>

      <CardContent class="q-pa-md">
        <q-input
          v-model="localEmailSettings.attachment_name"
          label="Attachment Name"
          dense
          filled
          hint="Do not include the extension."
        />
      </CardContent>

      <CardContent v-if="props.format === 'plaintext'" class="q-pa-md" style="padding-top: 0">
        <q-input
          v-model="localEmailSettings.attachment_extension"
          label="Attachment Extension"
          dense
          filled
          prefix="."
          hint="Enter the desired extension without a dot (e.g., csv, json, txt). Defaults to 'txt' if blank."
        />
      </CardContent>

      <CardFooter v-if="props.format === 'html'" class="q-pa-md">
        <Tooltip :content="&quot;The link will be automatically added at the end of the email body.&quot;">
          <template #trigger>
          <q-checkbox
          v-model="localEmailSettings.include_report_link"
          label="Include a direct link to view the report online (requires TRMM account authentication)." />
          </template>
        </Tooltip>
      </CardFooter>

      <CardFooter class="justify-end">
        <UiButton variant="ghost" v-close-popup >Cancel</UiButton>
        <UiButton variant="ghost" class="q-ml-sm" @click="submit">Save</UiButton>
      </CardFooter>
    </Card>
  </q-dialog>
</template>

<script lang="ts" setup>
import { reactive } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useDialogPluginComponent, extend } from "quasar";

import { EmailSettings, ReportFormat } from "../types/reporting";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";

const props = defineProps<{
  emailSettings: EmailSettings;
  format: ReportFormat;
}>();

const { dialogRef, onDialogHide, onDialogOK } = useDialogPluginComponent();
defineEmits(useDialogPluginComponent.emits);

const localEmailSettings = reactive<EmailSettings>(
  props.emailSettings
    ? extend({}, props.emailSettings)
    : {
        subject: "",
        body: "",
        attachment_name: "",
        attachment_extension: "",
        include_report_link: false,
      },
);

async function submit() {
  onDialogOK(localEmailSettings);
}
</script>
