<!--
Copyright (c) 2023-present Amidaware Inc.
This file is subject to the EE License Agreement.
For details, see: https://license.tacticalrmm.com/ee
-->

<template>
  <Card>
    <q-bar>
      {{ props.dataQuery ? "Edit Data Query" : "New Data Query" }}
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
        label="Data Query Name"
        filled
        dense
        style="width: 400px"
      />
      <q-space />
    </q-toolbar>

    <div
      ref="queryEditor"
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
import { reactive, ref, onMounted, onBeforeUnmount } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { extend, useQuasar } from "quasar";
import { useDialogComponent } from "@/composables/dialog";
import { useSharedReportDataQueries } from "../api/reporting";
import { until } from "@vueuse/shared";
import * as monaco from "monaco-editor";
import axios from "axios";

const $q = useQuasar();

// type imports
import { type ReportDataQuery } from "../types/reporting";
import { notifyError } from "@/utils/notify";
import Card from "@/components/ui/Card.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import UiButton from "@/components/ui/Button.vue";

// props
const props = defineProps<{
  dataQuery?: ReportDataQuery;
  editInTemplate?: boolean;
}>();

// emits
defineEmits(["ok", "hide"]);

// dialog setup
const { onDialogHide, onDialogOK } = useDialogComponent();

// new data query logic
const state: ReportDataQuery = props.dataQuery
  ? reactive(extend({}, props.dataQuery))
  : reactive({
      id: 0,
      name: "",
      json_query: {},
    });

const json_string = ref(JSON.stringify(state.json_query, null, 4));

const { isLoading, isError, addReportDataQuery, editReportDataQuery } =
  useSharedReportDataQueries;

async function submit() {
  try {
    state.json_query = JSON.parse(json_string.value);
  } catch (e) {
    notifyError(`There was an error parsing the json: ${e}`);
    return;
  }

  if (!props.editInTemplate) {
    props.dataQuery
      ? editReportDataQuery(state.id, state)
      : addReportDataQuery(state);

    await until(isLoading).not.toBeTruthy();
    if (isError.value) return;
  }
  onDialogOK(state);
}

const queryEditor = ref<HTMLElement | null>(null);
let editor: monaco.editor.IStandaloneCodeEditor;

async function loadEditor() {
  const r = await axios.get("/reporting/queryschema/");

  var modelUri = monaco.Uri.parse("model://new"); // a made up unique URI for our model
  var model = monaco.editor.createModel(json_string.value, "json", modelUri);

  monaco.languages.json.jsonDefaults.setDiagnosticsOptions({
    validate: true,
    schemas: [
      {
        uri: "schema://model-schema",
        fileMatch: [modelUri.toString()],
        schema: r.data,
      },
    ],
  });

  const theme = $q.dark.isActive ? "vs-dark" : "vs-light";

  // eslint-disable-next-line @typescript-eslint/no-non-null-assertion
  editor = monaco.editor.create(queryEditor.value!, {
    model: model,
    theme: theme,
  });

  editor.onDidChangeModelContent(() => {
    json_string.value = editor.getValue();
  });
}

function cleanupEditors() {
  editor.getModel()?.dispose();
  editor.dispose();
}

// the dialog host mounts this component when opened and unmounts it when
// closed, so these replace the old q-dialog @show / @before-hide handlers
onMounted(loadEditor);
onBeforeUnmount(cleanupEditors);
</script>
