<!--
Copyright (c) 2023-present Amidaware Inc.
This file is subject to the EE License Agreement.
For details, see: https://license.tacticalrmm.com/ee
-->

<template>
    <Card>
      <q-bar>
        New Base Template
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" @click="onDialogHide" ><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <q-toolbar>
        <q-input
          v-model="state.name"
          label="HTML Template Name"
          filled
          dense
          style="width: 400px"
        />
        <q-space />
      </q-toolbar>

      <div
        ref="htmlEditor"
        :style="{ height: `${$q.screen.height - 126}px` }"
      ></div>

      <CardFooter class="justify-end">
        <UiButton variant="ghost" @click="onDialogHide" >Cancel</UiButton>
        <UiButton variant="ghost" :loading="isLoading" @click="submit">Save</UiButton>
      </CardFooter>
    </Card>
</template>

<script setup lang="ts">
// composition imports
import { ref, reactive, onMounted, onBeforeUnmount } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { extend, useQuasar } from "quasar";
import { useDialogComponent } from "@/composables/dialog";
import { useSharedReportHTMLTemplates } from "../api/reporting";
import { until } from "@vueuse/shared";
import * as monaco from "monaco-editor";

const $q = useQuasar();

// type imports
import { type ReportHTMLTemplate } from "../types/reporting";
import Card from "@/components/ui/Card.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import UiButton from "@/components/ui/Button.vue";

// props
const props = defineProps<{
  template?: ReportHTMLTemplate;
  cloneTemplate?: ReportHTMLTemplate;
}>();

// emits
defineEmits(["ok", "hide"]);

const defaultTemplate = `<html>
    <head>
        <style>
            {{ css }}
        </style>
    </head>
    <body>
        \{% block content %\}\{% endblock %\}
    </body>
</html>
`;

// quasar dialog setup
const { onDialogHide, onDialogOK } = useDialogComponent();

// new html template logic
const state: ReportHTMLTemplate = props.template
  ? reactive(extend({}, props.template))
  : reactive({
      id: 0,
      name: props.cloneTemplate ? `Copy of ${props.cloneTemplate.name}` : "",
      html: props.cloneTemplate ? props.cloneTemplate.html : defaultTemplate,
    });

const { isLoading, isError, addReportHTMLTemplate, editReportHTMLTemplate } =
  useSharedReportHTMLTemplates;

async function submit() {
  props.template
    ? editReportHTMLTemplate(state.id, state)
    : addReportHTMLTemplate(state);

  // stops the dialog from closing when there is an error
  await until(isLoading).not.toBeTruthy();
  if (isError.value) return;

  onDialogOK();
}

const htmlEditor = ref<HTMLElement | null>(null);
let editor: monaco.editor.IStandaloneCodeEditor;

const theme = $q.dark.isActive ? "vs-dark" : "vs-light";

function loadEditor() {
  // eslint-disable-next-line @typescript-eslint/no-non-null-assertion
  editor = monaco.editor.create(htmlEditor.value!, {
    language: "html",
    value: state.html,
    theme: theme,
  });

  editor.onDidChangeModelContent(() => {
    state.html = editor.getValue();
  });
}

function cleanupEditors() {
  editor.dispose();
}

// the dialog host mounts this component when opened and unmounts it when
// closed, so these replace the old q-dialog @show / @before-hide handlers
onMounted(loadEditor);
onBeforeUnmount(cleanupEditors);
</script>
