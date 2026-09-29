<!--
Copyright (c) 2023-present Amidaware Inc.
This file is subject to the EE License Agreement.
For details, see: https://license.tacticalrmm.com/ee
-->

<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card style="width: 80vw">
      <q-bar>
        Insert Table
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup ><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <CardHeader>
        <q-option-group
          v-model="tableType"
          :options="tableTypeOptions"
          dense
          inline
        />
      </CardHeader>
      <CardContent v-if="tableType === 'variables'">
        <q-select
          v-model="source"
          :options="arrayOptions"
          outlined
          dense
          label="Data Source"
        />
      </CardContent>
      <CardFooter style="max-height: 60vh" class="scroll">
        <q-input v-model="output" filled type="textarea" autogrow />
      </CardFooter>
      <CardFooter class="justify-end">
        <UiButton variant="ghost" v-close-popup >Cancel</UiButton>
        <UiButton variant="ghost" @click="insert">Insert</UiButton>
      </CardFooter>
    </Card>
  </q-dialog>
</template>

<script setup lang="ts">
import { ref, computed, watch } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useDialogPluginComponent } from "quasar";
import { useSharedReportTemplates } from "../api/reporting";
import { capitalize } from "@/utils/format";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";

// emits
defineEmits([...useDialogPluginComponent.emits]);

const { variableAnalysis } = useSharedReportTemplates;

// quasar dialog setup
const { dialogRef, onDialogHide, onDialogOK } = useDialogPluginComponent();

const tableTypeOptions = [
  { value: "blank", label: "Blank" },
  { value: "variables", label: "From Variables" },
];

const blankOutput = `<table>
  <thead>
    <tr>
      <th></th>
    </tr>
  </thead>
  <tbody>
    <tr>
      <td></td>
    </tr>
  </tbody>
</table>`;

const tableType = ref<"blank" | "variables">("blank");
const source = ref("");
const output = ref(blankOutput);

// watch for source change and get list of columns
watch(source, (newSource) => {
  let columns = [] as string[];
  for (let key in variableAnalysis.value)
    if (
      variableAnalysis.value[key] !== "Object" &&
      key.startsWith(newSource + "[0]")
    )
      columns.push(key.replace(newSource + "[0].", ""));

  generateTable(columns);
});

watch(tableType, (newValue) => {
  if (newValue === "blank") output.value = blankOutput;
});

// compute the arrayOptions
const arrayOptions = computed(() => {
  let options = [];
  for (let key in variableAnalysis.value)
    if (variableAnalysis.value[key].toLowerCase().startsWith("array"))
      options.push(key);
  return options;
});

function capitalizeHeader(header: string) {
  let words = header.split("__");

  // get the last two words
  if (words.length > 1) {
    words = words.slice(-2);
  }

  const columnName = words.join("_");

  return columnName
    .split("_")
    .map((word) => capitalize(word))
    .join(" ");
}

function generateTable(columns: string[]) {
  let headers = "";
  let cells = "";
  columns.forEach((column) => {
    headers += `\t<th>${capitalizeHeader(column)}</th>\n`;
    cells += `\t<td>{{ item.${column} }}</td>\n`;
  });

  if (!headers) {
    headers = "\t<th>Column Name</th>";
  }

  if (!cells) {
    cells = "\t<td>{{ item }}</td>";
  }

  output.value = `<table>
  <thead>
    <tr>
${headers}
    </tr>
  </thead>
  <tbody>
    {% for item in ${source.value} %}
    <tr>
${cells}
    </tr>
    {% endfor %}
  </tbody>
</table>
`;
}

function insert() {
  onDialogOK(output.value);
}
</script>
