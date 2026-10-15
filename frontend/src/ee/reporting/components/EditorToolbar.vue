<!--
Copyright (c) 2023-present Amidaware Inc.
This file is subject to the EE License Agreement.
For details, see: https://license.tacticalrmm.com/ee
-->

<template>
  <q-bar>
    <q-btn-dropdown
      label="Formatting"
      flat
      dense
      auto-close
      :ripple="false"
      @hide="_editor.focus()"
    >
      <q-list dense>
        <q-item clickable @click="insertHeader('#')">
          <q-item-section>
            <q-item-label>Heading 1</q-item-label>
          </q-item-section>
        </q-item>

        <q-item clickable @click="insertHeader('##')">
          <q-item-section>
            <q-item-label>Heading 2</q-item-label>
          </q-item-section>
        </q-item>

        <q-item clickable @click="insertHeader('###')">
          <q-item-section>
            <q-item-label>Heading 3</q-item-label>
          </q-item-section>
        </q-item>

        <q-item clickable @click="insertHeader('####')">
          <q-item-section>
            <q-item-label>Heading 4</q-item-label>
          </q-item-section>
        </q-item>

        <q-item clickable @click="insertHeader('#####')">
          <q-item-section>
            <q-item-label>Heading 5</q-item-label>
          </q-item-section>
        </q-item>

        <q-item clickable @click="insertHeader('######')">
          <q-item-section>
            <q-item-label>Heading 6</q-item-label>
          </q-item-section>
        </q-item>
      </q-list>
    </q-btn-dropdown>

    <q-btn-dropdown
      label="Section"
      flat
      dense
      auto-close
      :ripple="false"
      @hide="_editor.focus()"
    >
      <q-list dense>
        <q-item clickable @click="insertSection('section')">
          <q-item-section>
            <q-item-label>Section</q-item-label>
          </q-item-section>
        </q-item>

        <q-item clickable @click="insertSection('chapter')">
          <q-item-section>
            <q-item-label>Chapter</q-item-label>
          </q-item-section>
        </q-item>

        <q-item clickable @click="insertSection('header')">
          <q-item-section>
            <q-item-label>Header</q-item-label>
          </q-item-section>
        </q-item>

        <q-item clickable @click="insertSection('footer')">
          <q-item-section>
            <q-item-label>Footer</q-item-label>
          </q-item-section>
        </q-item>

        <q-item clickable @click="insertSection('nav')">
          <q-item-section>
            <q-item-label>Nav</q-item-label>
          </q-item-section>
        </q-item>

        <q-item clickable @click="insertSection('div')">
          <q-item-section>
            <q-item-label>Div</q-item-label>
          </q-item-section>
        </q-item>
        <q-item clickable @click="insertSection('article')">
          <q-item-section>
            <q-item-label>Article</q-item-label>
          </q-item-section>
        </q-item>
      </q-list>
    </q-btn-dropdown>

    <Tooltip :content="&quot;Bold&quot;">
      <template #trigger>
      <UiButton variant="ghost" size="icon" aria-label="format_bold" :ripple="false" @click="insertBold"><Bold class="h-4 w-4" /></UiButton>
      </template>
    </Tooltip>
    <Tooltip :content="&quot;Italic&quot;">
      <template #trigger>
      <UiButton variant="ghost" size="icon" aria-label="format_italic" :ripple="false" @click="insertItalic"><Italic class="h-4 w-4" /></UiButton>
      </template>
    </Tooltip>
    <q-separator vertical inset />
    <Tooltip :content="&quot;Numbered List&quot;">
      <template #trigger>
      <UiButton variant="ghost" size="icon" aria-label="format_list_numbered" :ripple="false" @click="insertNumberedList"><ListOrdered class="h-4 w-4" /></UiButton>
      </template>
    </Tooltip>
    <Tooltip :content="&quot;Bullet List&quot;">
      <template #trigger>
      <UiButton variant="ghost" size="icon" aria-label="format_list_bulleted" :ripple="false" @click="insertBulletList"><List class="h-4 w-4" /></UiButton>
      </template>
    </Tooltip>
    <q-separator vertical inset />
    <Tooltip :content="&quot;Block Quote&quot;">
      <template #trigger>
      <UiButton variant="ghost" size="icon" aria-label="format_quote" :ripple="false" @click="insertBlockQuote"><Quote class="h-4 w-4" /></UiButton>
      </template>
    </Tooltip>
    <q-separator vertical inset />
    <Tooltip :content="&quot;Undo&quot;">
      <template #trigger>
      <UiButton variant="ghost" size="icon" aria-label="undo" :ripple="false" @click="undo"><Undo2 class="h-4 w-4" /></UiButton>
      </template>
    </Tooltip>
    <Tooltip :content="&quot;Redo&quot;">
      <template #trigger>
      <UiButton variant="ghost" size="icon" aria-label="redo" :ripple="false" @click="redo"><Redo2 class="h-4 w-4" /></UiButton>
      </template>
    </Tooltip>
    <q-separator vertical inset />
    <Tooltip :content="&quot;Code Block&quot;">
      <template #trigger>
      <UiButton variant="ghost" size="icon" aria-label="code" :ripple="false" @click="insertCodeBlock"><Code class="h-4 w-4" /></UiButton>
      </template>
    </Tooltip>
    <Tooltip :content="&quot;Link&quot;">
      <template #trigger>
      <UiButton variant="ghost" :ripple="false"><Link class="h-4 w-4" /><q-menu>
          <div class="no-wrap q-pa-md">
            <div class="text-subtitle1">Create Link</div>
            <q-input v-model="linkText" label="Text" type="text" />

            <q-input v-model="linkUrl" label="Url" type="text" />

            <UiButton variant="ghost" v-close-popup
               class="full-width q-mt-sm" @click="insertLink">Insert Link</UiButton>
          </div>
        </q-menu></UiButton>
      </template>
    </Tooltip>
    <Tooltip :content="&quot;Image&quot;">
      <template #trigger>
      <UiButton variant="ghost" size="icon" aria-label="image" :ripple="false" @click="insertImage"><Image class="h-4 w-4" /></UiButton>
      </template>
    </Tooltip>
    <Tooltip :content="&quot;Horizontal Rule&quot;">
      <template #trigger>
      <UiButton variant="ghost" size="icon" aria-label="horizontal_rule" :ripple="false" @click="insertHr"><Minus class="h-4 w-4" /></UiButton>
      </template>
    </Tooltip>
    <q-separator vertical inset />

    <!-- Jinja Block -->
    <Tooltip :content="&quot;Jinja {% %} block&quot;">
      <template #trigger>
      <UiButton variant="ghost" :ripple="false" @click="insertJinjaBlock('block [name]', 'endblock')">{% %}</UiButton>
      </template>
    </Tooltip>

    <Tooltip :content="&quot;Jinja template data&quot;">
      <template #trigger>
      <UiButton variant="ghost" :ripple="false" @click="insertJinjaData()">{{ }}</UiButton>
      </template>
    </Tooltip>

    <Tooltip :content="&quot;Jinja for loop&quot;">
      <template #trigger>
      <UiButton variant="ghost" :ripple="false" @click="insertJinjaBlock('for item in items', 'endfor')">{% for </UiButton>
      </template>
    </Tooltip>

    <Tooltip :content="&quot;Jinja if condition&quot;">
      <template #trigger>
      <UiButton variant="ghost" :ripple="false" @click="insertJinjaBlock('if [condition]', 'endif')">{% if</UiButton>
      </template>
    </Tooltip>

    <q-separator vertical inset />

    <Tooltip :content="&quot;Add Data Query&quot;">
      <template #trigger>
      <UiButton variant="ghost" size="icon" aria-label="mdi-database-plus-outline" :ripple="false" @click="openQueryAddDialog"><Database class="h-4 w-4" /></UiButton>
      </template>
    </Tooltip>

    <Tooltip :content="&quot;Insert Saved Data Query&quot;">
      <template #trigger>
      <UiButton variant="ghost" size="icon" aria-label="mdi-database-arrow-down" :ripple="false" @click="insertDataQuery"><Database class="h-4 w-4" /></UiButton>
      </template>
    </Tooltip>

    <Tooltip :content="&quot;Edit Data Query&quot;">
      <template #trigger>
      <UiButton variant="ghost" size="icon" aria-label="mdi-database-edit" :ripple="false" @click="editDataQuery"><Database class="h-4 w-4" /></UiButton>
      </template>
    </Tooltip>

    <Tooltip :content="&quot;Table&quot;">
      <template #trigger>
      <UiButton variant="ghost" size="icon" aria-label="mdi-table-large-plus" :ripple="false" @click="openTableMaker"><Table class="h-4 w-4" /></UiButton>
      </template>
    </Tooltip>

    <!-- <UiButton variant="ghost" :ripple="false" @click="openChartDialog"><BarChart3 class="h-4 w-4" /><q-tooltip :delay="500">Add chart</q-tooltip></UiButton> -->

    <slot name="buttons"></slot>
  </q-bar>
</template>

<script setup lang="ts">
// composition imports
import { ref, toRaw, onMounted } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useQuasar } from "quasar";
import * as monaco from "monaco-editor";
import { parse, stringify } from "yaml";
import { openDialog } from "@/composables/dialog";

// ui import
import ReportDataQueryForm from "./ReportDataQueryForm.vue";
import DataQuerySelect from "./DataQuerySelect.vue";
import ReportAssetSelect from "./ReportAssetSelect.vue";
// import ReportChartSelect from "./ReportChartSelect.vue";
import ReportTableMaker from "./ReportTableMaker.vue";

// utils
import { convertCamelCase } from "@/utils/format";

// types
import { ReportDataQuery, ReportTemplateType } from "../types/reporting";
import { notifyWarning, notifySuccess } from "@/utils/notify";
import UiButton from "@/components/ui/Button.vue";

// props
const props = defineProps<{
  editor: monaco.editor.IStandaloneCodeEditor;
  variablesEditor: monaco.editor.IStandaloneCodeEditor;
  templateType: ReportTemplateType;
}>();

const $q = useQuasar();

const _editor = toRaw(props.editor);
const isMultiLineSelection = ref(false);

// link insert refs
const linkUrl = ref("");
const linkText = ref("");

onMounted(() => {
  // disable certain toolbar options if a multiline text selection is made
  _editor.onDidChangeCursorSelection((evt) => {
    isMultiLineSelection.value = monaco.Selection.spansMultipleLines(
      evt.selection,
    );
  });
});

// toolbar actions
function insertHeader(header: string) {
  if (props.templateType === "markdown") insertPrefix("#", header.length);
  else insertWrap(`<h${header.length}>`, `</h${header.length}>`);
  _editor.focus();
}

function insertBold() {
  if (props.templateType === "markdown") insertWrap("**", "**");
  else insertWrap("<b>", "</b>");
  _editor.focus();
}

function insertItalic() {
  if (props.templateType === "markdown") insertWrap("*", "*");
  else insertWrap("<i>", "</i>");
  _editor.focus();
}

function insertNumberedList() {
  if (props.templateType === "markdown") insertPrefix("1.");
  else insert("<ol>\n\t<li></li>\n\t<li></li>\n</ol>", true);
  _editor.focus();
}

function insertBulletList() {
  if (props.templateType === "markdown") insertPrefix("*");
  else insert("<ul>\n\t<li></li>\n\t<li></li>\n</ul>", true);
  _editor.focus();
}

function insertBlockQuote() {
  if (props.templateType === "markdown") insertPrefix(">");
  else insertWrap("<blockquote>", "</blockquote>", true);
  _editor.focus();
}

function insertCodeBlock() {
  if (props.templateType === "markdown") {
    if (isMultiLineSelection.value) {
      insertWrap("```\n", "\n```", true);
    } else {
      insertWrap("`", "`");
    }
  } else {
    insertWrap("<code>", "</code>");
  }
  _editor.focus();
}

function _getDataSourcesInTemplate() {
  let variablesJson = parse(props.variablesEditor.getValue()) || {};

  if (!("data_sources" in variablesJson) || !variablesJson.data_sources)
    return null;
  else return variablesJson["data_sources"];
}

function _saveDataSourcesInTemplate(
  dataQuery: ReportDataQuery,
  convertNameToCamelCase = true,
) {
  let variablesJson = parse(props.variablesEditor.getValue()) || {};

  if (!("data_sources" in variablesJson) || !variablesJson.data_sources) {
    variablesJson["data_sources"] = {};
  }

  const dataQueryName = convertNameToCamelCase
    ? convertCamelCase(dataQuery.name)
    : dataQuery.name;
  variablesJson["data_sources"][dataQueryName] = dataQuery.json_query;
  props.variablesEditor?.setValue(stringify(variablesJson));
}

function openQueryAddDialog() {
  openDialog(ReportDataQueryForm, { maximized: true }).onOk(
    (dataQuery: ReportDataQuery) => {
      _saveDataSourcesInTemplate(dataQuery);
    },
  );
}

function insertDataQuery() {
  openDialog(DataQuerySelect, {
    width: "400px",
  }).onOk((dataQuery: ReportDataQuery) => {
    _saveDataSourcesInTemplate(dataQuery);
    notifySuccess(`${dataQuery.name} was saved successfully in template`);
  });
}

function editDataQuery() {
  const dataSources = _getDataSourcesInTemplate();

  if (!dataSources) {
    notifyWarning("No data sources exist in template variables");
    return;
  }

  openDialog(DataQuerySelect, {
    width: "400px",
    componentProps: {
      dataSources,
    },
  }).onOk((dataQuery) => {
    openDialog(ReportDataQueryForm, {
      componentProps: {
        dataQuery: dataQuery,
        editInTemplate: true,
      },
      maximized: true,
    }).onOk((dataQuery: ReportDataQuery) => {
      _saveDataSourcesInTemplate(dataQuery, false);
      notifySuccess(`${dataQuery.name} was saved successfully in template`);
    });
  });
}

// function openChartDialog() {
//   $q.dialog({
//     component: ReportChartSelect,
//   }).onOk((data) => {
//     let variablesJson = parse(props.variablesEditor.getValue()) || {};
//     const optionsJson = parse(data.options);

//     if (!("charts" in variablesJson) || !variablesJson.charts) {
//       variablesJson["charts"] = {};
//     }

//     variablesJson["charts"][convertCamelCase(data.name)] = {
//       chartType: data.chartType,
//       outputType: data.outputType,
//       options: optionsJson,
//     };

//     props.variablesEditor?.setValue(stringify(variablesJson));
//   });
// }

function insertLink() {
  if (props.templateType === "markdown")
    insert(`[${linkText.value}](${linkUrl.value})`);
  else insert(`<a href="${linkUrl.value}">${linkText.value}</a>`);
  _editor.focus();
}

function insertImage() {
  openDialog(ReportAssetSelect, {
    width: "400px",
    componentProps: {
      templateType: props.templateType,
    },
  })
    .onOk((text) => {
      insert(text);
    })
    .onDismiss(() => _editor.focus());
}

function redo() {
  _editor.trigger("toolbar", "redo", null);
  _editor.focus();
}

function undo() {
  _editor.trigger("toolbar", "undo", null);
  _editor.focus();
}

function insertHr() {
  if (props.templateType === "markdown") insert("---", true);
  else insert("<hr />", true);
  _editor.focus();
}

function openTableMaker() {
  openDialog(ReportTableMaker, {
    width: "80vw",
  }).onOk((table) => {
    insert(table, true);
    _editor.focus();
  });
  _editor.focus();
}

type Section =
  | "article"
  | "div"
  | "section"
  | "header"
  | "footer"
  | "nav"
  | "chapter";

function insertSection(section: Section) {
  if (props.templateType === "markdown") {
    const tag = section.slice(0, 1).toUpperCase();
    insertWrap(`~~${tag}~~\n`, `\n~~/${tag}~~`, true);
  } else {
    insertWrap(`<${section}>`, `</${section}>`, true);
  }
  _editor.focus();
}

function insertJinjaBlock(open: string, end: string) {
  insertWrap(`{% ${open} %}`, `{% ${end} %}`, true);
  _editor.focus();
}

function insertJinjaData() {
  insertWrap("{{", "}}");
  _editor.focus();
}

// inserts text on a new line below the cursor position
function insert(text: string, moveToNewLine = false) {
  const model = _editor.getModel();
  const selections = _editor.getSelections();
  if (!model || !selections) return;

  let operations = [] as monaco.editor.IIdentifiedSingleEditOperation[];
  for (let selection of selections) {
    const end = selection.getEndPosition();

    let editSelection = moveToNewLine
      ? monaco.Selection.fromPositions({
          lineNumber: end.lineNumber,
          column: model.getLineMaxColumn(end.lineNumber),
        })
      : selection;

    const editText = moveToNewLine ? `\n${text}\n` : text;
    operations.push({
      text: editText,
      range: editSelection,
      forceMoveMarkers: true,
    });
  }

  model.pushEditOperations(selections, operations, (/*operations*/) => {
    return selections;
  });
}

// inserts a prefix before selected text
function insertPrefix(prefix: string, prefixCount = 1) {
  const model = _editor.getModel();
  const selections = _editor.getSelections();
  if (!model || !selections) return;

  let operations = [] as monaco.editor.IIdentifiedSingleEditOperation[];
  let newSelections = [] as monaco.Selection[];
  for (let selection of selections) {
    const start = selection.getStartPosition();
    const end = selection.getEndPosition();

    let editSelection = monaco.Selection.fromPositions(
      { lineNumber: start.lineNumber, column: 0 },
      {
        lineNumber: end.lineNumber,
        column: model.getLineMaxColumn(end.lineNumber),
      },
    );
    let replacementText = [] as string[];

    newSelections.push(editSelection);

    // loop over line numbers
    for (let i = start.lineNumber; i <= end.lineNumber; i++) {
      let text = model?.getLineContent(i).trimStart();

      // prefix and prefix character amount match so should toggle off prefix in editor
      const re_toggle = new RegExp(`^\\${prefix}{${prefixCount}}\\s`);
      const re_replace = new RegExp(`^\\${prefix}+\\s`);

      if (text.match(re_toggle)) {
        // remove prefix since it is present already (toggled off)
        text = text.replace(prefix.repeat(prefixCount), "").trimStart();
      } else {
        // add prefix
        text = `${prefix.repeat(prefixCount)} ${text
          ?.replace(re_replace, "")
          .trimStart()}`;
      }

      replacementText.push(text);
    }

    operations.push({
      text: replacementText.join("\n"),
      range: editSelection,
      forceMoveMarkers: true,
    });
  }

  model.pushEditOperations(selections, operations, (/*operations*/) => {
    return newSelections;
  });
}

// wraps selected text beginning with a prefix and ending with a suffix
function insertWrap(prefix: string, suffix: string, includeWholeLine = false) {
  const model = _editor.getModel();
  const selections = _editor.getSelections();
  if (!model || !selections) return;

  let operations = [] as monaco.editor.IIdentifiedSingleEditOperation[];
  for (let selection of selections) {
    const start = selection.getStartPosition();
    const end = selection.getEndPosition();

    let editSelection = includeWholeLine
      ? monaco.Selection.fromPositions(
          { lineNumber: start.lineNumber, column: 0 },
          {
            lineNumber: end.lineNumber,
            column: model.getLineMaxColumn(end.lineNumber),
          },
        )
      : selection;

    const text = `${prefix}${model.getValueInRange(editSelection)}${suffix}`;

    operations.push({
      text: text,
      range: editSelection,
      forceMoveMarkers: true,
    });
  }

  model.pushEditOperations(selections, operations, (operations) => {
    return operations.map((operation) =>
      monaco.Selection.fromRange(
        operation.range,
        monaco.SelectionDirection.LTR,
      ),
    );
  });
}
</script>
