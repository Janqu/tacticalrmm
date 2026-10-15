<!--
Copyright (c) 2023-present Amidaware Inc.
This file is subject to the EE License Agreement.
For details, see: https://license.tacticalrmm.com/ee
-->

<template>
  <Card style="width: 600px">
    <q-bar>
      Add Chart
      <q-space />
      <Tooltip :content="&quot;Close&quot;">
        <template #trigger>
        <UiButton variant="ghost" size="icon" aria-label="close" @click="onDialogHide" ><X class="h-4 w-4" /></UiButton>
        </template>
      </Tooltip>
    </q-bar>
    <CardHeader>
      <q-input v-model="chartName" outlined dense label="Chart Name" />
    </CardHeader>
    <CardContent>
      <q-select
        v-model="chartType"
        :options="chartOptions"
        outlined
        dense
        label="Chart Type"
        map-options
        emit-value
      />
    </CardContent>
    <CardContent>
      <q-option-group
        v-model="outputType"
        :options="outputOptions"
        dense
        inline
      />
    </CardContent>
    <CardFooter>
      <div
        ref="chartEditor"
        :style="{ height: `${$q.screen.height / 2}px` }"
      ></div>
    </CardFooter>
    <CardFooter>
      <q-space />
      <UiButton variant="ghost" @click="onDialogHide">Cancel</UiButton>
      <UiButton variant="ghost" @click="submit">Select</UiButton>
    </CardFooter>
  </Card>
</template>

<script lang="ts" setup>
import { ref, computed, onMounted, onUnmounted } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useQuasar } from "quasar";
import { useDialogComponent } from "@/composables/dialog";
import * as monaco from "monaco-editor";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";

// setup quasar
const $q = useQuasar();

// emits
defineEmits(["ok", "hide"]);

// dialog host setup
const { onDialogHide, onDialogOK } = useDialogComponent();

const chartOptions = [
  { value: "bar", label: "Bar" },
  { value: "pie", label: "Pie" },
  { value: "line", label: "Line" },
];

const outputOptions = [
  { value: "image", label: "Image" },
  { value: "html", label: "Html" },
];

const chartName = ref("");
const chartType = ref("bar");
const outputType = ref("image");
const options = ref("");

const output = computed(() => ({
  name: chartName.value,
  chartType: chartType.value,
  outputType: outputType.value,
  options: options.value,
}));

function submit() {
  onDialogOK(output.value);
}

const chartEditor = ref<HTMLElement | null>(null);
let editor: monaco.editor.IStandaloneCodeEditor;

function loadEditor() {
  var modelUri = monaco.Uri.parse("model://new"); // a made up unique URI for our model
  var model = monaco.editor.createModel(options.value, "yaml", modelUri);

  const theme = $q.dark.isActive ? "vs-dark" : "vs-light";

  // eslint-disable-next-line @typescript-eslint/no-non-null-assertion
  editor = monaco.editor.create(chartEditor.value!, {
    model: model,
    theme: theme,
    minimap: { enabled: false },
  });

  editor.onDidChangeModelContent(() => {
    options.value = editor.getValue();
  });
}

onMounted(loadEditor);

onUnmounted(() => {
  editor.getModel()?.dispose();
  editor.dispose();
});
</script>
