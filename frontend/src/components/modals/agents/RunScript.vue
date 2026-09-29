<template>
  <q-dialog
    ref="dialogRef"
    @hide="onDialogHide"
    persistent
    @keydown.esc="onDialogHide"
    :maximized="maximized"
  >
    <Card class="dialog-plugin" style="min-width: 60vw">
      <div class="flex items-center gap-2 px-4 py-2 min-h-10 text-sm bg-transparent text-foreground">
        <Terminal class="h-4 w-4" />
        <span class="text-base font-semibold tracking-tight">
          Run a script on {{ agent.hostname }}
        </span>
        <div class="flex-1 min-w-0" />
        <UiButton
          variant="ghost"
          size="icon"
          aria-label="Minimize"
          :disabled="!maximized"
          @click="maximized = false"
        >
          <Minimize2 class="h-4 w-4" />
        </UiButton>
        <UiButton
          variant="ghost"
          size="icon"
          aria-label="Maximize"
          :disabled="maximized"
          @click="maximized = true"
        >
          <Maximize2 class="h-4 w-4" />
        </UiButton>
        <UiButton variant="ghost" size="icon" aria-label="Close" v-close-popup>
          <X class="h-4 w-4" />
        </UiButton>
      </div>
      <Separator />
      <q-form @submit.prevent="sendScript">
        <CardHeader>
          <tactical-dropdown
            :rules="[(val: number) => !!val || '*Required']"
            v-model="state.script"
            :options="filterByPlatformOptions"
            label="Select script"
            outlined
            mapOptions
            filterable
          >
            <template v-slot:after>
              <UiButton variant="ghost" size="sm" @click="openScriptURL"><Info class="h-4 w-4" /><q-tooltip
                  v-if="syntax"
                  class="bg-white text-primary text-body1"
                  >{{ syntax }}</q-tooltip
                ></UiButton>
            </template>
          </tactical-dropdown>
        </CardHeader>
        <CardContent>
          <tactical-dropdown
            v-model="state.args"
            label="Script Arguments (press Enter after typing each argument)"
            filled
            use-input
            multiple
            hide-dropdown-icon
            input-debounce="0"
            new-value-mode="add"
          />
        </CardContent>
        <CardContent>
          <tactical-dropdown
            v-model="state.env_vars"
            :label="envVarsLabel"
            filled
            use-input
            multiple
            hide-dropdown-icon
            input-debounce="0"
            new-value-mode="add"
          />
        </CardContent>
        <CardContent v-if="!state.run_on_server">
          <q-option-group
            v-model="state.output"
            :options="outputOptions"
            color="primary"
            inline
            dense
          />
        </CardContent>
        <CardContent v-if="state.output === 'email'">
          <div class="gap-2">
            <q-radio
              dense
              v-model="state.emailMode"
              val="default"
              label="Use email addresses from global settings"
            />
            <q-radio
              dense
              v-model="state.emailMode"
              val="custom"
              label="Custom emails"
            />
          </div>
        </CardContent>
        <CardContent v-if="state.emailMode === 'custom' && state.output === 'email'">
          <tactical-dropdown
            v-model="state.emails"
            label="Email recipients (press Enter after typing each email)"
            filled
            use-input
            multiple
            hide-dropdown-icon
            input-debounce="0"
            new-value-mode="add"
          />
        </CardContent>
        <CardContent v-if="state.output === 'collector'">
          <tactical-dropdown
            :rules="[(val: number) => !!val || '*Required']"
            outlined
            v-model="state.custom_field"
            :options="customFieldOptions"
            label="Select custom field"
            mapOptions
            filterable
          />
          <q-checkbox v-model="state.save_all_output" label="Save all output" />
        </CardContent>
        <CardContent>
          <q-checkbox
            v-if="agent.plat === 'windows' && !state.run_on_server"
            v-model="state.run_as_user"
            label="Run As User"
          >
            <q-tooltip>{{ runAsUserToolTip }}</q-tooltip>
          </q-checkbox>
          <q-checkbox
            v-if="!hosted"
            :disable="!server_scripts_enabled"
            v-model="state.run_on_server"
            label="Run On Server"
            @update:model-value="ret = null"
          >
            <q-tooltip v-if="!server_scripts_enabled"
              >Enable server side scripts globally to activate this
              feature.</q-tooltip
            >
            <q-tooltip v-else
              >Run the script on the Tactical RMM server in the context of this
              agent.</q-tooltip
            >
          </q-checkbox>
        </CardContent>
        <CardContent>
          <q-input
            v-model.number="state.timeout"
            dense
            outlined
            type="number"
            style="max-width: 150px"
            label="Timeout (seconds)"
            stack-label
            :rules="[
              (val) => !!val || '*Required',
              (val) => val >= 5 || 'Minimum is 5 seconds',
            ]"
          />
        </CardContent>
        <CardFooter class="px-4 py-4 justify-end">
          <UiButton variant="ghost" type="button" v-close-popup>
            Cancel
          </UiButton>
          <UiButton variant="brand" type="submit" :disabled="loading">
            <Loader2 v-if="loading" class="h-4 w-4 animate-spin" />
            <span>Run</span>
          </UiButton>
        </CardFooter>
        <CardContent v-if="ret !== null" class="pl-4 pr-4 pt-0 m-0 scroll" style="max-height: 50vh">
          <script-output-copy-clip
            v-if="!state.run_on_server"
            label="Output"
            :data="ret"
          />
          <Separator />
          <pre v-if="!state.run_on_server">{{ ret }}</pre>
          <CardFooter v-if="state.run_on_server" class="scroll">
            <div>
              Run Time:
              <code>{{ ret.execution_time }} seconds</code>
              <br />Return Code:
              <code>{{ ret.retcode }}</code>
              <br />
            </div>
            <br />
            <div v-if="ret.stdout">
              <script-output-copy-clip
                label="Standard Output"
                :data="ret.stdout"
              />
              <Separator />
              <pre>{{ ret.stdout }}</pre>
            </div>
            <div v-if="ret.stderr">
              <script-output-copy-clip
                label="Standard Error"
                :data="ret.stderr"
              />
              <Separator />
              <pre>{{ ret.stderr }}</pre>
            </div>
          </CardFooter>
        </CardContent>
      </q-form>
    </Card>
  </q-dialog>
</template>

<script setup lang="ts">
// composition imports
import { computed, ref, watch } from "vue";
import { useDialogPluginComponent, openURL } from "quasar";
import { Terminal, X, Minimize2, Maximize2, Loader2 } from "lucide-vue-next";
import { useScriptDropdown } from "@/composables/scripts";
import { useCustomFieldDropdown } from "@/composables/core";
import { runScript } from "@/api/agents";
import { notifySuccess } from "@/utils/notify";
import { envVarsLabel, runAsUserToolTip } from "@/constants/constants";

//ui imports
import UiButton from "@/components/ui/Button.vue";
import TacticalDropdown from "@/components/ui/TacticalDropdown.vue";
import ScriptOutputCopyClip from "@/components/scripts/ScriptOutputCopyClip.vue";

// types
import type { Agent } from "@/types/agents";
import { useConfigStore } from "@/stores";
import Separator from "@/components/ui/Separator.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";

// store
const hosted = computed(() => useConfigStore().hosted);
const server_scripts_enabled = computed(
  () => useConfigStore().serverScriptsEnabled,
);

// static data
const outputOptions = [
  { label: "Wait for Output", value: "wait" },
  { label: "Fire and Forget", value: "forget" },
  { label: "Email results", value: "email" },
  { label: "Save results to Custom Field", value: "collector" },
  { label: "Save results to Agent Notes", value: "note" },
];

// emits
defineEmits([...useDialogPluginComponent.emits]);

// props
const props = defineProps<{
  agent: Agent;
  script?: number;
}>();

// setup quasar dialog plugin
const { dialogRef, onDialogHide } = useDialogPluginComponent();

// setup dropdowns
const {
  script,
  filterByPlatformOptions,
  defaultTimeout,
  defaultArgs,
  defaultEnvVars,
  syntax,
  link,
} = useScriptDropdown({
  script: props.script,
  plat: props.agent.plat,
  onMount: true,
});
const { customFieldOptions } = useCustomFieldDropdown({ onMount: true });

// main run script functionaity
const state = ref({
  output: "wait",
  emails: [],
  emailMode: "default",
  custom_field: null,
  save_all_output: false,
  script,
  args: defaultArgs,
  env_vars: defaultEnvVars,
  timeout: defaultTimeout,
  run_as_user: false,
  run_on_server: false,
});

const ret = ref(null);
const loading = ref(false);
const maximized = ref(false);

async function sendScript() {
  ret.value = null;
  loading.value = true;

  ret.value = await runScript(props.agent.agent_id, state.value);
  loading.value = false;
  if (state.value.output === "forget") {
    onDialogHide();
    if (ret.value) notifySuccess(ret.value);
  }
}

function openScriptURL() {
  link.value ? openURL(link.value) : null;
}

// watchers
watch(
  [() => state.value.output, () => state.value.emailMode],
  () => (state.value.emails = []),
);
</script>
