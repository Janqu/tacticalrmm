<template>
  <q-dialog
    ref="dialogRef"
    maximized
    @hide="onDialogHide"
    @show="loadEditor"
    @before-hide="unloadEditor"
  >
    <Card class="q-dialog-plugin">
      <div class="flex items-center gap-2 px-4 py-2 min-h-10 text-sm bg-transparent text-foreground">
        <Code2 class="h-4 w-4" />
        <span class="pr-2 text-base font-semibold tracking-tight">
          {{ title }}
        </span>
        <UiButton
          v-if="!snippet && openAIEnabled"
          variant="outline"
          size="sm"
          :disabled="loading"
          @click="generateScriptOpenAI"
        >
          <Sparkles class="h-4 w-4" />
          <span>Generate Script</span>
        </UiButton>
        <UiButton
          v-if="openAIEnabled"
          variant="outline"
          size="sm"
          :disabled="loading"
          class="ml-1"
          @click="openAIChat"
        >
          <MessageSquare class="h-4 w-4" />
          <span>AI Chat</span>
        </UiButton>
        <div class="flex-1 min-w-0" />
        <UiButton variant="ghost" size="icon" aria-label="Close" v-close-popup>
          <X class="h-4 w-4" />
        </UiButton>
      </div>
      <Separator />
      <div class="row">
        <q-input
          :rules="[(val: string) => !!val || '*Required']"
          class="p-2 col-4"
          v-model="snippet.name"
          label="Name"
          filled
          dense
        />
        <q-select
          v-model="snippet.shell"
          :options="shellOptions"
          class="p-2 col-2"
          label="Shell Type"
          options-dense
          filled
          dense
          emit-value
          map-options
        />
        <q-input
          class="p-2 col-6"
          filled
          dense
          v-model="snippet.desc"
          label="Description"
        />
      </div>

      <div
        ref="snippetEditor"
        :style="{ height: `${$q.screen.height - 132}px` }"
      ></div>

      <CardFooter class="px-4 py-4 justify-end">
        <UiButton variant="ghost" type="button" v-close-popup>
          Cancel
        </UiButton>
        <UiButton
          variant="brand"
          type="button"
          :disabled="loading"
          @click="submit"
        >
          <Loader2 v-if="loading" class="h-4 w-4 animate-spin" />
          <span>Save</span>
        </UiButton>
      </CardFooter>
    </Card>
  </q-dialog>
</template>

<script setup lang="ts">
// composable imports
import { ref, watch, reactive, computed } from "vue";
import { useQuasar } from "quasar";
import { Code2, X, Sparkles, MessageSquare, Loader2 } from "lucide-vue-next";
import { generateScript } from "@/api/core";
import { useDialogPluginComponent } from "quasar";
import { saveScriptSnippet, editScriptSnippet } from "@/api/scripts";
import { notifySuccess } from "@/utils/notify";

// ui imports
import UiButton from "@/components/ui/Button.vue";
import * as monaco from "monaco-editor";
import AIScriptChatDialog from "@/components/scripts/AIScriptChatDialog.vue";

import jsonWorker from "monaco-editor/esm/vs/language/json/json.worker?worker";
import cssWorker from "monaco-editor/esm/vs/language/css/css.worker?worker";
import htmlWorker from "monaco-editor/esm/vs/language/html/html.worker?worker";
import jsWorker from "monaco-editor/esm/vs/language/typescript/ts.worker?worker";
import editorWorker from "monaco-editor/esm/vs/editor/editor.worker?worker";

// https://github.com/microsoft/monaco-editor/issues/4045#issuecomment-1723787448
self.MonacoEnvironment = {
  getWorker: function (workerId, label) {
    switch (label) {
      case "json":
        return new jsonWorker();
      case "css":
      case "scss":
      case "less":
        return new cssWorker();
      case "html":
      case "handlebars":
      case "razor":
        return new htmlWorker();
      case "typescript":
      case "javascript":
        return new jsWorker();
      default:
        return new editorWorker();
    }
  },
};

// types
import type { ScriptSnippet } from "@/types/scripts";

// static data
import { shellOptions } from "@/composables/scripts";
import { useConfigStore } from "@/stores";
import Separator from "@/components/ui/Separator.vue";
import Card from "@/components/ui/Card.vue";
import CardFooter from "@/components/ui/CardFooter.vue";

// props
const props = defineProps<{ snippet?: ScriptSnippet }>();

// emits
defineEmits([...useDialogPluginComponent.emits]);

// quasar dialog setup
const { dialogRef, onDialogHide, onDialogOK } = useDialogPluginComponent();

// setup quasar
const $q = useQuasar();

// setup store
const openAIEnabled = computed(() => useConfigStore().openAIIntegrationEnabled);

// snippet form logic
const snippet: ScriptSnippet = props.snippet
  ? reactive(Object.assign({}, props.snippet))
  : reactive({ name: "", code: "", shell: "powershell" });
const loading = ref(false);

const title = computed(() => {
  if (props.snippet) {
    return `Editing ${snippet.name}`;
  } else {
    return "Adding New Script Snippet";
  }
});

// convert highlighter language to match what ace expects
const lang = computed(() => {
  switch (snippet.shell) {
    case "cmd":
      return "bat";
    case "powershell":
      return "powershell";
    case "python":
      return "python";
    case "shell":
    case "nushell":
      return "shell";
    case "deno":
      return "typescript";
    default:
      return "";
  }
});

async function submit() {
  loading.value = true;
  try {
    const result = props.snippet
      ? await editScriptSnippet(snippet)
      : await saveScriptSnippet(snippet);
    onDialogOK();
    notifySuccess(result);
  } catch (e) {
    console.error(e);
  }

  loading.value = false;
}

const snippetEditor = ref<HTMLElement | null>(null);
let editor: monaco.editor.IStandaloneCodeEditor;

function loadEditor() {
  var model = monaco.editor.createModel(snippet.code, lang.value);

  const theme = $q.dark.isActive ? "vs-dark" : "vs-light";

  // eslint-disable-next-line @typescript-eslint/no-non-null-assertion
  editor = monaco.editor.create(snippetEditor.value!, {
    automaticLayout: true,
    model: model,
    theme: theme,
  });

  editor.onDidChangeModelContent(() => {
    snippet.code = editor.getValue();
  });

  // watch for changes in language
  watch(lang, () => {
    monaco.editor.setModelLanguage(model, lang.value);
  });
}

function unloadEditor() {
  editor.getModel()?.dispose();
  editor.dispose();
  onDialogHide();
}

function generateScriptOpenAI() {
  $q.dialog({
    title: "Ask ChatGPT what you need!",
    prompt: {
      model: `${lang.value} code that `,
      type: "text",
    },
    cancel: true,
    persistent: true,
  }).onOk(async (data) => {
    const completion = await generateScript({
      prompt: data,
    });
    snippet.code = completion;
  });
}

function openAIChat() {
  $q.dialog({
    component: AIScriptChatDialog,
    componentProps: {
      language: lang.value,
      currentCode: snippet.code,
      onInsert: (code: string) => {
        snippet.code = code;
        editor.setValue(code);
      },
    },
  });
}
</script>
