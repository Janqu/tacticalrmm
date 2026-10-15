<template>
  <main class="rdp-root">
    <q-spinner-dots v-if="!loaded" color="primary" size="64px" />
    <section v-else-if="!available" class="rdp-card" role="status">
      <div class="text-h6">RDP ist nicht verfügbar</div>
      <div class="text-body2 text-grey-7">{{ unavailableMessage }}</div>
    </section>
    <template v-else>
      <header class="rdp-bar">
        <strong>{{ hostname }}</strong>
        <span role="status" aria-live="polite">{{ statusLabel }}</span>
        <q-btn
          v-if="connectionState === 'connected' || connectionState === 'connecting'"
          flat dense label="Trennen" @click="disconnect"
        />
      </header>
      <q-form
        v-if="connectionState === 'idle' || connectionState === 'error' || connectionState === 'closed'"
        class="rdp-card rdp-form" autocomplete="off" @submit.prevent="connect"
      >
        <div class="text-h6">Windows-Anmeldung</div>
        <q-input v-model="credentials.username" outlined label="Benutzername" autocomplete="off" maxlength="256" required />
        <q-input v-model="credentials.password" outlined type="password" label="Passwort" autocomplete="new-password" maxlength="1024" required />
        <q-input v-model="credentials.domain" outlined label="Domäne (optional)" autocomplete="off" maxlength="256" />
        <div v-if="errorMessage" class="text-negative" role="alert">{{ errorMessage }}</div>
        <q-btn color="primary" type="submit" label="Verbinden" />
      </q-form>
      <div
        ref="stage" class="rdp-stage"
        :class="{ 'rdp-stage--visible': connectionState === 'connecting' || connectionState === 'connected' }"
        tabindex="0" aria-label="RDP-Remotedesktop. Zum Steuern anklicken."
        @focus="focused = true" @blur="focused = false" @pointerdown="focusStage"
      ></div>
    </template>
  </main>
</template>

<script setup>
import Guacamole from "@pelotech/guacamole-common-js";
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref } from "vue";
import { useMeta } from "quasar";
import { useRoute } from "vue-router";
import {
  agentSupportsRemoteProxy,
  createAgentRemoteProxySession,
  fetchAgent,
  getAgentRemoteProxyURL,
  remoteProxyEnabled,
} from "@/api/agents";

const { params } = useRoute();
const stage = ref(null);
const loaded = ref(false);
const hostname = ref("");
const available = ref(false);
const focused = ref(false);
const connectionState = ref("idle");
const errorMessage = ref("");
const credentials = reactive({ username: "", password: "", domain: "" });
let client;
let keyboard;
let mouse;
let resizeObserver;
let connectionAttempt = 0;

const unavailableMessage = computed(() =>
  remoteProxyEnabled()
    ? `${hostname.value || "Dieser Agent"} unterstützt den sicheren RDP-Tunnel noch nicht.`
    : "Der sichere Go-Tunnel ist deaktiviert.",
);
const statusLabel = computed(
  () => ({ idle: "Bereit", connecting: "Verbindet…", connected: "Verbunden", closed: "Getrennt", error: "Fehler" })[connectionState.value],
);

onMounted(async () => {
  try {
    const agent = await fetchAgent(params.agent_id);
    hostname.value = agent?.hostname || "Dieser Agent";
    available.value = agentSupportsRemoteProxy(agent, "rdp_tunnel");
    useMeta({ title: `${hostname.value} | RDP` });
  } finally {
    loaded.value = true;
  }
});

onBeforeUnmount(disconnect);

async function connect() {
  if (!available.value || !credentials.username || !credentials.password) return;
  const attempt = ++connectionAttempt;
  closeClient();
  connectionState.value = "connecting";
  errorMessage.value = "";
  try {
    const { session_id } = await createAgentRemoteProxySession(params.agent_id, {
      protocol: "rdp",
      port: 3389,
      username: credentials.username,
      password: credentials.password,
      domain: credentials.domain,
      clipboard: false,
      file_transfer: false,
      drive: false,
      audio: false,
    });
    credentials.username = "";
    credentials.password = "";
    credentials.domain = "";
    if (attempt !== connectionAttempt || typeof session_id !== "string" || !session_id || session_id.length > 128)
      throw new Error("invalid session");

    await nextTick();
    const tunnel = new Guacamole.WebSocketTunnel(
      getAgentRemoteProxyURL(params.agent_id, session_id),
    );
    client = new Guacamole.Client(tunnel);
    client.onclipboard = null;
    client.onfile = null;
    client.onfilesystem = null;
    client.onerror = () => fail(attempt);
    client.onstatechange = (state) => {
      if (attempt !== connectionAttempt) return;
      if (state === Guacamole.Client.State.CONNECTED) {
        connectionState.value = "connected";
        resizeRemote();
      } else if (state === Guacamole.Client.State.DISCONNECTED && connectionState.value !== "error") {
        connectionState.value = "closed";
      }
    };

    const display = client.getDisplay().getElement();
    stage.value.replaceChildren(display);
    keyboard = new Guacamole.Keyboard(stage.value);
    keyboard.onkeydown = (keysym) => {
      if (!focused.value) return false;
      client.sendKeyEvent(1, keysym);
      return false;
    };
    keyboard.onkeyup = (keysym) => {
      if (focused.value) client.sendKeyEvent(0, keysym);
    };
    mouse = new Guacamole.Mouse(display);
    mouse.onEach(["mousedown", "mousemove", "mouseup"], (event) => {
      if (focused.value) client.sendMouseState(event.state, true);
    });
    resizeObserver = new ResizeObserver(resizeRemote);
    resizeObserver.observe(stage.value);
    client.connect("");
  } catch {
    fail(attempt);
  }
}

function resizeRemote() {
  if (!client || !stage.value) return;
  const width = Math.max(1, Math.min(7680, Math.floor(stage.value.clientWidth)));
  const height = Math.max(1, Math.min(4320, Math.floor(stage.value.clientHeight)));
  client.sendSize(width, height);
}

function focusStage() {
  stage.value?.focus({ preventScroll: true });
}

function fail(attempt) {
  if (attempt !== connectionAttempt) return;
  errorMessage.value = "Die sichere RDP-Verbindung konnte nicht hergestellt werden.";
  connectionState.value = "error";
  closeClient();
}

function closeClient() {
  resizeObserver?.disconnect();
  resizeObserver = undefined;
  keyboard?.reset();
  keyboard = undefined;
  mouse = undefined;
  focused.value = false;
  try {
    client?.disconnect();
  } catch {
    // A broken tunnel is already disconnected.
  }
  client = undefined;
  stage.value?.replaceChildren();
}

function disconnect() {
  connectionAttempt++;
  closeClient();
  connectionState.value = "closed";
}
</script>

<style scoped>
.rdp-root {
  align-items: center;
  background: #111827;
  color: #f9fafb;
  display: flex;
  flex-direction: column;
  min-height: 100vh;
}
.rdp-bar {
  align-items: center;
  display: flex;
  gap: 16px;
  justify-content: space-between;
  min-height: 48px;
  padding: 8px 16px;
  width: 100%;
}
.rdp-card {
  background: white;
  color: #1f2937;
  margin: auto;
  max-width: 440px;
  padding: 24px;
  text-align: center;
  width: calc(100% - 32px);
}
.rdp-form {
  display: grid;
  gap: 16px;
}
.rdp-stage {
  display: none;
  flex: 1;
  min-height: 0;
  overflow: hidden;
  outline: none;
  width: 100%;
}
.rdp-stage--visible {
  display: block;
}
</style>
