<template>
  <q-dialog
    ref="dialogRef"
    @hide="onDialogHide"
    persistent
    @keydown.esc="onDialogHide"
  >
    <Card class="q-dialog-plugin" :style="{ 'min-width': ret || streamOutput ? '70vw' : '40vw' }">
      <q-bar>
        Send command on {{ agent.hostname }}
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <q-form @submit="submit">
        <CardHeader>
          <p>Shell</p>
          <div class="q-gutter-sm">
            <q-radio
              v-if="agent.plat !== 'windows'"
              dense
              v-model="state.shell"
              val="/bin/bash"
              label="Bash"
              @update:model-value="state.custom_shell = null"
            />
            <q-radio
              v-if="agent.plat !== 'windows'"
              dense
              v-model="state.shell"
              val="custom"
              label="Custom"
            />
            <q-radio
              v-if="agent.plat === 'windows'"
              dense
              v-model="state.shell"
              val="cmd"
              label="CMD"
            />
            <q-radio
              v-if="agent.plat === 'windows'"
              dense
              v-model="state.shell"
              val="powershell"
              label="Powershell"
            />
          </div>
        </CardHeader>
        <CardContent v-if="agent.plat === 'windows'">
          <Tooltip :content="(runAsUserToolTip)">
            <template #trigger>
            <q-checkbox v-model="state.run_as_user" label="Run As User" />
            </template>
          </Tooltip>
        </CardContent>
        <CardContent v-if="state.shell === 'custom'">
          <q-input
            v-model="state.custom_shell"
            outlined
            label="Custom shell"
            stack-label
            placeholder="/usr/bin/python3"
            :rules="[(val) => !!val || '*Required']"
          />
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
              (val) => val >= 10 || 'Minimum is 10 seconds',
              (val) => val <= 3600 || 'Maximum is 3600 seconds',
            ]"
          />
        </CardContent>
        <CardContent class="q-pb-xs">
          <q-input
            v-model="state.cmd"
            outlined
            label="Command"
            stack-label
            :placeholder="cmdPlaceholder(state.shell)"
            :rules="[(val) => !!val || '*Required']"
          />
        </CardContent>
        <CardFooter class="justify-between">
          <q-toggle v-model="useStreaming" label="Stream Output" />
          <div>
            <UiButton variant="ghost" v-close-popup>Cancel</UiButton>
            <UiButton variant="ghost" :loading="loading" type="submit">Send</UiButton>
          </div>
        </CardFooter>
        <CardContent v-if="ret !== null"><script-output-copy-clip label="Output" :data="ret" /> <q-separator
        /></CardContent>
        <CardContent v-if="ret !== null" class="q-pl-md q-pr-md q-pt-none q-ma-none scroll" style="max-height: 50vh">
          <pre>{{ ret }}</pre>
        </CardContent>
        <CardFooter v-if="showStream" class="q-py-xs">
          <command-stream
            :key="`${runId}`"
            :agent-id="agent.agent_id"
            :cmd="streamCmd"
            :shell="state.shell"
            :run_as_user="state.run_as_user"
            :custom_shell="state.custom_shell"
            :timeout="state.timeout"
            @updateOutput="(val) => (streamOutput = val)"
            @streamLoaded="loading = false"
            @streamClosed="loading = false"
          />
        </CardFooter>
      </q-form>
    </Card>
  </q-dialog>
</template>

<script>
// composition imports
import { ref, nextTick } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useDialogPluginComponent } from "quasar";
import { sendAgentCommand } from "@/api/agents";
import { cmdPlaceholder } from "@/composables/agents";
import { runAsUserToolTip } from "@/constants/constants";

import ScriptOutputCopyClip from "@/components/scripts/ScriptOutputCopyClip.vue";
import CommandStream from "@/components/agents/CommandStream.vue";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";

export default {
  name: "SendCommand",
  components: {



    UiButton,


    CardHeader, CardContent, CardFooter,

    Card,
    ScriptOutputCopyClip,
    CommandStream,
  
    Tooltip,},
  emits: [...useDialogPluginComponent.emits],
  props: {
    agent: !Object,
  },
  setup(props) {
    const { dialogRef, onDialogHide } = useDialogPluginComponent();

    const state = ref({
      shell: props.agent.plat === "windows" ? "cmd" : "/bin/bash",
      cmd: null,
      timeout: 30,
      custom_shell: null,
      run_as_user: false,
    });

    const loading = ref(false);
    const ret = ref(null);
    const useStreaming = ref(false);
    const showStream = ref(false);
    const streamOutput = ref("");
    const streamCmd = ref("");
    const streamShell = ref("");
    const streamTimeout = ref(30);
    const runId = ref(0);

    async function submit() {
      loading.value = true;
      ret.value = null;
      streamOutput.value = "";
      showStream.value = false;

      if (useStreaming.value) {
        streamCmd.value = state.value.cmd;
        streamShell.value = state.value.shell;
        streamTimeout.value = state.value.timeout;
        await nextTick();
        runId.value++;
        showStream.value = true;
        return;
      }

      try {
        ret.value = await sendAgentCommand(props.agent.agent_id, state.value);
      } catch (e) {
        console.error(e);
      }
      loading.value = false;
    }

    return {
      // reactive data
      dialogRef,
      onDialogHide,
      state,
      loading,
      ret,
      useStreaming,
      streamOutput,
      showStream,
      streamCmd,
      streamShell,
      streamTimeout,
      runId,
      submit,
      runAsUserToolTip,
      cmdPlaceholder,
    };
  },
};
</script>
