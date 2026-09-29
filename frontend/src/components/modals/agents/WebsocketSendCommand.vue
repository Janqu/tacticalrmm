<template>
  <q-dialog
    ref="dialogRef"
    @hide="onDialogHide"
    persistent
    @keydown.esc="onDialogHide"
  >
    <Card class="q-dialog-plugin" :style="{ 'min-width': !ret ? '40vw' : '70vw' }">
      <div class="flex items-center gap-2 px-4 py-2 min-h-10 text-sm bg-transparent text-foreground">
        <Terminal class="h-4 w-4" />
        <span class="text-base font-semibold tracking-tight">
          Send command on {{ agent.hostname }}
        </span>
        <div class="flex-1 min-w-0" />
        <q-chip
          v-if="!wsConnected"
          class="bg-destructive text-destructive-foreground"
          icon="error"
          size="sm"
        >
          Websocket disconnected!
        </q-chip>
        <div class="flex-1 min-w-0" />
        <UiButton variant="ghost" size="icon" aria-label="Close" v-close-popup>
          <X class="h-4 w-4" />
        </UiButton>
      </div>
      <q-form @submit="submit">
        <CardHeader>
          <p>Shell</p>
          <div class="gap-2">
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
        <CardContent>
          <q-input
            v-model="state.cmd"
            outlined
            label="Command"
            stack-label
            :placeholder="cmdPlaceholder(state.shell)"
            :rules="[(val) => !!val || '*Required']"
          />
        </CardContent>
        <CardFooter class="px-4 py-4 justify-end">
          <UiButton variant="ghost" type="button" v-close-popup>
            Cancel
          </UiButton>
          <UiButton
            variant="brand"
            type="submit"
            :disabled="loading || !wsConnected"
          >
            <Loader2 v-if="loading" class="h-4 w-4 animate-spin" />
            <span>Send</span>
          </UiButton>
        </CardFooter>
        <CardFooter v-if="ret !== null" class="pl-4 pr-4 pt-0 m-0 scroll" style="max-height: 50vh">
          <pre>{{ ret }}</pre>
        </CardFooter>
      </q-form>
    </Card>
  </q-dialog>
</template>

<script>
// composition imports
import { ref, computed, onMounted, onBeforeUnmount } from "vue";
import { useDialogPluginComponent } from "quasar";
import { Terminal, X, Loader2 } from "lucide-vue-next";
import { cmdPlaceholder } from "@/composables/agents";
import { getWSUrl } from "@/websocket/channels";

import UiButton from "@/components/ui/Button.vue";
import { useAuthStore } from "@/stores";
import {  } from "@/stores";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";

export default {
  name: "SendCommand",
  emits: [...useDialogPluginComponent.emits],
  components: {

CardHeader, CardContent, CardFooter,
Card,UiButton, Terminal, X, Loader2 },
  props: {
    agent: !Object,
  },
  setup(props) {
    // setup quasar dialog plugin
    const { dialogRef, onDialogHide } = useDialogPluginComponent();

    // run command logic
    const state = ref({
      shell: props.agent.plat === "windows" ? "cmd" : "/bin/bash",
      cmd: null,
      timeout: 30,
      custom_shell: null,
      agent_id: props.agent.agent_id,
    });

    const loading = ref(false);
    const ret = ref(null);

    // websocket
    const ws = ref(null);
    const wsConnected = ref(false);

    function setupWS() {
      const token = computed(() => useAuthStore().token);
      console.log("Starting send command websocket");
      let url = getWSUrl("sendcmd", token.value);
      ws.value = new WebSocket(url);
      ws.value.onopen = () => {
        wsConnected.value = true;
        console.log("Send command websocket connected");
      };
      ws.value.onmessage = (e) => {
        const data = JSON.parse(e.data);
        ret.value = data.ret;
        loading.value = false;
      };
      ws.value.onclose = () => {
        console.log("Send command websocket disconnected");
        wsConnected.value = false;
      };
      ws.value.onerror = () => {
        wsConnected.value = false;
        console.log("Send command websocket error");
        ws.value.onclose();
      };
    }

    function submit() {
      ret.value = null;
      loading.value = true;
      ret.value = ws.value.send(JSON.stringify(state.value));
    }

    onMounted(() => {
      setupWS();
    });

    onBeforeUnmount(() => {
      ws.value.close();
    });

    return {
      // reactive data
      state,
      loading,
      ret,
      wsConnected,

      // methods
      submit,
      cmdPlaceholder,

      // quasar dialog
      dialogRef,
      onDialogHide,
    };
  },
};
</script>
