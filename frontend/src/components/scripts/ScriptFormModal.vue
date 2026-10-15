<template>
  <Card class="q-dialog-plugin">
      <div class="flex items-center gap-2 px-4 py-2 min-h-10 text-sm bg-transparent text-foreground">
        <FileCode2 class="h-4 w-4" />
        <span class="pr-2 text-base font-semibold tracking-tight">
          {{ title }}
        </span>
        <UiButton
          v-if="!script && openAIEnabled"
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
        <UiButton variant="ghost" size="icon" aria-label="Close" @click="closeEditor">
          <X class="h-4 w-4" />
        </UiButton>
      </div>
      <Separator />
      <q-banner
        v-if="script.script_body && missingShebang"
        dense
        inline-actions
        class="text-black bg-warning"
      >
        <template v-slot:avatar>
          <AlertTriangle class="text-center" /> </template
        >Shell/Python scripts on Linux/Mac need a shebang at the top of the
        script e.g. <code>#!/bin/bash</code> or <code>#!/usr/bin/python3</code
        ><br />Add one to get rid of this warning. Ignore if windows.
      </q-banner>
      <div class="row p-2">
        <q-scroll-area
          :thumb-style="{
            right: '4px',
            borderRadius: '5px',
            width: '5px',
            opacity: '0.75',
          }"
          :bar-style="{
            right: '2px',
            borderRadius: '9px',
            width: '9px',
            opacity: '0.2',
          }"
          class="col-4 mb-0 pb-0"
          :style="{ height: `${$q.screen.height - 106}px` }"
        >
          <div class="gap-2 pr-2">
            <q-input
              filled
              dense
              :readonly="readonly"
              v-model="script.name"
              label="Name"
              :rules="[(val) => !!val || '*Required']"
              hide-bottom-space
            />
            <q-input
              filled
              dense
              :readonly="readonly"
              v-model="script.description"
              label="Description"
              type="textarea"
              rows="2"
            />
            <q-select
              :readonly="readonly"
              options-dense
              filled
              dense
              v-model="script.shell"
              :options="shellOptions"
              emit-value
              map-options
              label="Shell Type"
            />
            <tactical-dropdown
              v-model="script.supported_platforms"
              :options="agentPlatformOptions"
              label="Supported Platforms (All supported if blank)"
              clearable
              mapOptions
              filled
              multiple
              :readonly="readonly"
            />
            <tactical-dropdown
              filled
              v-model="script.category"
              :options="categories"
              use-input
              clearable
              new-value-mode="add-unique"
              filterable
              label="Category"
              :readonly="readonly"
              hide-bottom-space
            />
            <tactical-dropdown
              v-model="script.args"
              label="Script Arguments (press Enter after typing each argument)"
              filled
              use-input
              multiple
              hide-dropdown-icon
              input-debounce="0"
              new-value-mode="add"
              :readonly="readonly"
            />
            <tactical-dropdown
              v-model="script.env_vars"
              :label="envVarsLabel"
              filled
              use-input
              multiple
              hide-dropdown-icon
              input-debounce="0"
              new-value-mode="add"
              :readonly="readonly"
            />
            <q-input
              type="number"
              filled
              dense
              :readonly="readonly"
              v-model.number="script.default_timeout"
              label="Timeout (seconds)"
              :rules="[(val) => val >= 5 || 'Minimum is 5']"
              hide-bottom-space
            />
            <q-input
              label="Syntax"
              v-model="script.syntax"
              dense
              filled
              autogrow
              :readonly="readonly"
            />
            <q-checkbox
              v-model="script.run_as_user"
              label="Run As User (Windows only)"
            >
              <q-tooltip
                >Setting this value on the script model will always override any
                'Run As User' checkboxes in the UI and force this script to
                always be run in the context of the logged in user. If no user
                is logged in, the script will run as SYSTEM.
              </q-tooltip>
            </q-checkbox>
          </div>
        </q-scroll-area>
        <div
          ref="scriptEditor"
          class="col-8 mb-0 pb-0"
          :style="{ height: `${$q.screen.height - 106}px` }"
        ></div>
      </div>
      <CardFooter>
        <tactical-dropdown
          style="width: 550px"
          dense
          :loading="agentLoading"
          filled
          v-model="agent"
          :options="agentOptions"
          label="Agent to run test script on"
          mapOptions
          filterable
        >
          <template v-slot:after>
            <UiButton
              variant="brand"
              :disabled="
                !agent || !script.script_body || !script.default_timeout
              "
              @click="openTestScriptModal('agent')"
            >
              Test Script
            </UiButton>
            <UiButton
              v-if="!hosted"
              variant="secondary"
              :disabled="
                !script.script_body ||
                !script.default_timeout ||
                !server_scripts_enabled
              "
              @click="openTestScriptModal('server')"
            >
              Test on Tactical's Server
              <q-tooltip
                anchor="top middle"
                self="bottom middle"
                transition-show="fade"
                transition-hide="fade"
              >
                <div>
                  <strong>Runs on Tactical RMM local Linux Server.</strong
                  ><br />
                  Only available interpreters or frameworks will be used.<br />
                  <em>Example:</em> PowerShell scripts require PowerShell to be
                  installed on the system.
                </div>
              </q-tooltip>
            </UiButton>
          </template>
        </tactical-dropdown>
        <div class="flex-1 min-w-0" />
        <UiButton variant="ghost" type="button" @click="closeEditor">
          Cancel
        </UiButton>
        <UiButton
          v-if="!readonly"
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
</template>

<script setup lang="ts">
// composable imports
import { ref, reactive, watch, computed, onMounted, onBeforeUnmount } from "vue";
import { useQuasar } from "quasar";
import { useDialogComponent, openDialog } from "@/composables/dialog";
import { FileCode2, X, Sparkles, MessageSquare, Loader2, AlertTriangle } from "lucide-vue-next";;
import { saveScript, editScript, downloadScript } from "@/api/scripts";
import { useAgentDropdown, agentPlatformOptions } from "@/composables/agents";
import { generateScript } from "@/api/core";
import { notifyError, notifySuccess } from "@/utils/notify";

// ui imports
import UiButton from "@/components/ui/Button.vue";
import TestScriptModal from "@/components/scripts/TestScriptModal.vue";
import AIScriptChatDialog from "@/components/scripts/AIScriptChatDialog.vue";
import TacticalDropdown from "@/components/ui/TacticalDropdown.vue";
import * as monaco from "monaco-editor";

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
import type { Script } from "@/types/scripts";

// static data
import { shellOptions } from "@/composables/scripts";
import { envVarsLabel } from "@/constants/constants";
import { useConfigStore } from "@/stores";
import Separator from "@/components/ui/Separator.vue";
import Card from "@/components/ui/Card.vue";
import CardFooter from "@/components/ui/CardFooter.vue";

// props
const props = withDefaults(
  defineProps<{
    script?: Script;
    categories?: string[];
    readonly: boolean;
    clone?: boolean;
  }>(),
  {
    clone: false,
    readonly: false,
  },
);

// emits
defineEmits(["ok", "hide"]);

// setup dialog plugin
const { onDialogHide, onDialogOK } = useDialogComponent();
const $q = useQuasar();

// setup store
const openAIEnabled = computed(() => useConfigStore().openAIIntegrationEnabled);

// setup agent dropdown
const { agent, agentOptions, getAgentOptions } = useAgentDropdown();
const hosted = computed(() => useConfigStore().hosted);
const server_scripts_enabled = computed(
  () => useConfigStore().serverScriptsEnabled,
);

// script form logic
const script: Script = props.script
  ? reactive(Object.assign({}, { ...props.script, script_body: "" }))
  : reactive({
      name: "",
      shell: "powershell",
      default_timeout: 90,
      args: [],
      script_body: "",
      run_as_user: false,
      env_vars: [],
    });

if (props.clone) script.name = `(Copy) ${script.name}`;
const loading = ref(false);
const agentLoading = ref(false);

const missingShebang = computed(() => {
  if (script.shell === "shell" || script.shell === "python") {
    return !script.script_body.startsWith("#!");
  } else {
    return false;
  }
});

const title = computed(() => {
  if (props.script) {
    return props.readonly
      ? `Viewing ${script.name}`
      : props.clone
        ? `Copying ${script.name}`
        : `Editing ${script.name}`;
  } else {
    return "Adding new script";
  }
});

// convert highlighter language to match what ace expects
const lang = computed(() => {
  switch (script.shell) {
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
  let result = "";
  try {
    // edit existing script
    if (props.script && !props.clone) {
      result = await editScript(script);

      // add or save cloned script
    } else {
      result = await saveScript(script);
    }

    onDialogOK();
    notifySuccess(result);
  } catch (e) {
    console.error(e);
  }

  loading.value = false;
}

function openTestScriptModal(ctx: string) {
  if (ctx === "server" && !script.script_body.startsWith("#!")) {
    notifyError(
      "A shebang is required at the top of the script to specify the interpreter's path. Please ensure your script begins with a shebang line.",
      7000,
    );
    return;
  }
  openDialog(TestScriptModal, {
    componentProps: {
      script: { ...script },
      agent: agent.value,
      ctx: ctx,
    },
  });
}

const scriptEditor = ref<HTMLElement | null>(null);
let editor: monaco.editor.IStandaloneCodeEditor;

function loadEditor() {
  var model = monaco.editor.createModel(script.script_body, lang.value);

  const theme = $q.dark.isActive ? "vs-dark" : "vs-light";

  // eslint-disable-next-line @typescript-eslint/no-non-null-assertion
  editor = monaco.editor.create(scriptEditor.value!, {
    readOnly: props.readonly,
    automaticLayout: true,
    model: model,
    theme: theme,
  });

  editor.onDidChangeModelContent(() => {
    script.script_body = editor.getValue();
  });

  // get code if editing or cloning script
  if (props.script)
    downloadScript(script.id, { with_snippets: props.readonly }).then((r) => {
      script.script_body = r.code;
      editor.setValue(r.code);

      // need to add this in the download function otherwise the above will trigger an edit
      watch(
        () => script.script_body,
        () => {
          edited.value = true;
        },
      );
    });
  else {
    watch(
      () => script.script_body,
      () => {
        edited.value = true;
      },
    );
  }

  // watch for changes in language
  watch(lang, () => {
    monaco.editor.setModelLanguage(model, lang.value);
  });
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
    script.script_body = completion;
  });
}

function openAIChat() {
  openDialog(AIScriptChatDialog, {
    persistent: true,
    width: "700px",
    componentProps: {
      language: lang.value,
      currentCode: script.script_body,
      onInsert: (code: string) => {
        script.script_body = code;
        editor.setValue(code);
      },
    },
  });
}

// add are you sure prompt to unsaved script
const edited = ref(false);

function closeEditor() {
  if (edited.value)
    $q.dialog({
      title: "You have unsaved changes. Are you sure you want to close?",
      cancel: true,
      ok: true,
    }).onOk(async () => {
      onDialogHide();
    });
  else onDialogHide();
}

// the dialog host blocks its own default escape-close (noEscapeDismiss,
// set by the opener) so this handler decides instead, same as the original
// q-dialog's "no-esc-dismiss" + "@keydown.esc.stop" combination
function handleEscape(e: KeyboardEvent) {
  if (e.key === "Escape") closeEditor();
}

// component life cycle hooks
onMounted(async () => {
  loadEditor();
  window.addEventListener("keydown", handleEscape);
  agentLoading.value = true;
  await getAgentOptions();
  agentLoading.value = false;
});

onBeforeUnmount(() => {
  window.removeEventListener("keydown", handleEscape);
  editor.getModel()?.dispose();
  editor.dispose();
});
</script>
