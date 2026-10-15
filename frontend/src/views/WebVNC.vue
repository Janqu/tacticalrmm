<template>
  <div class="q-video" :style="{ height: `${$q.screen.height - 26}px` }">
    <div v-if="!connected" class="qdt-vnc-empty">
      <q-spinner-dots v-if="!loaded" color="primary" size="64px" />
      <div v-else class="text-h6">{{ title }}</div>
      <div class="text-body2 text-grey-7">
        {{ message }}
      </div>
    </div>
    <div ref="screen" class="qdt-vnc-screen" :class="{ hidden: !connected }" />
  </div>
</template>

<script setup lang="ts">
import RFB from "@novnc/novnc";
import { computed, ref, onBeforeUnmount, onMounted } from "vue";
import { useRoute } from "vue-router";
import { useMeta } from "quasar";

import {
  agentSupportsRemoteProxy,
  createAgentRemoteProxySession,
  fetchAgent,
  getAgentRemoteProxyURL,
  remoteProxyEnabled,
} from "@/api/agents";

const { params } = useRoute();
const loaded = ref(false);
const connected = ref(false);
const screen = ref<HTMLElement | null>(null);
const hostname = ref("");
const available = ref(false);
let client: RFB | null = null;
const title = computed(() =>
  available.value ? "Sichere VNC-Verbindung" : "VNC ist nicht verfügbar",
);
const message = computed(() => {
  if (!remoteProxyEnabled()) return "Der sichere Go-Tunnel ist deaktiviert.";
  if (!available.value)
    return `${hostname.value || "Dieser Agent"} unterstützt den sicheren VNC-Tunnel noch nicht.`;
  return "Sichere Verbindung wird hergestellt…";
});

async function loadAgent() {
  try {
    const data = await fetchAgent(params.agent_id);
    hostname.value = data?.hostname || "Dieser Agent";
    available.value = agentSupportsRemoteProxy(data, "vnc_tunnel");
    useMeta({
      title: `${hostname.value} | VNC`,
    });
    if (available.value && screen.value) {
      const session = await createAgentRemoteProxySession(params.agent_id, {
        protocol: "vnc",
        port: 5900,
      });
      client = new RFB(
        screen.value,
        getAgentRemoteProxyURL(params.agent_id, session.session_id),
      );
      client.scaleViewport = true;
      client.resizeSession = false;
      client.viewOnly = false;
      client.clipViewport = false;
      client.addEventListener("connect", () => (connected.value = true));
      client.addEventListener("disconnect", () => (connected.value = false));
      client.addEventListener("credentialsrequired", () => {
        const password = window.prompt("VNC-Passwort");
        if (password === null) client?.disconnect();
        else client?.sendCredentials({ password });
      });
    }
  } finally {
    loaded.value = true;
  }
}

onMounted(loadAgent);
onBeforeUnmount(() => client?.disconnect());
</script>

<style scoped>
.qdt-vnc-empty {
  align-items: center;
  background: #f7f8fa;
  color: #1f2933;
  display: flex;
  flex-direction: column;
  gap: 8px;
  height: 100%;
  justify-content: center;
  padding: 24px;
  text-align: center;
}

.qdt-vnc-screen {
  background: #111;
  height: 100%;
  overflow: hidden;
  width: 100%;
}

.hidden {
  height: 0;
  overflow: hidden;
}
</style>
