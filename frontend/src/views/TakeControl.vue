<template>
  <div class="remote-root">
    <header class="remote-bar">
      <div class="remote-identity">
        <Tooltip content="Zurück zur Übersicht">
          <template #trigger>
            <UiButton
              variant="ghost"
              size="icon"
              aria-label="Zurück"
              @click="goBack"
              ><ArrowLeft class="h-4 w-4"
            /></UiButton>
          </template>
        </Tooltip>
        <Cast class="h-5 w-5 remote-icon" />
        <div>
          <div class="remote-hostname">{{ hostname || "Remote Desktop" }}</div>
          <div v-if="client || site" class="remote-meta">
            {{ [client, site].filter(Boolean).join(" · ") }}
          </div>
        </div>
      </div>
      <div
        class="remote-status"
        :class="`remote-status--${statusKind}`"
        role="status"
        aria-live="polite"
      >
        <span></span>{{ statusLabel }}
      </div>
      <div class="remote-display-tools">
        <template v-if="connectionState === 'streaming'">
          <Tooltip content="Remote-Zwischenablage lokal kopieren">
            <template #trigger>
              <UiButton variant="ghost" size="icon" aria-label="Remote-Zwischenablage lokal kopieren" :disabled="clipboardPullPending" @click="pullClipboard">
                <ClipboardCopy class="h-4 w-4" />
              </UiButton>
            </template>
          </Tooltip>
          <Tooltip content="Lokale Zwischenablage zum Remote-Gerät senden">
            <template #trigger>
              <UiButton variant="ghost" size="icon" aria-label="Lokale Zwischenablage zum Remote-Gerät senden" :disabled="clipboardPushPending" @click="pushClipboard">
                <ClipboardPaste class="h-4 w-4" />
              </UiButton>
            </template>
          </Tooltip>
          <UiButton variant="ghost" size="icon" aria-label="Remote-Tastenkombination senden" title="Remote-Tastenkombination senden">
            <Keyboard class="h-4 w-4" />
            <q-menu auto-close>
              <q-list dense>
                <q-item v-for="shortcut in shortcutOptions" :key="shortcut.name" clickable :aria-label="`${shortcut.label} senden`" @click="sendShortcut(shortcut.name)">
                  <q-item-section>{{ shortcut.label }}</q-item-section>
                </q-item>
              </q-list>
            </q-menu>
          </UiButton>
          <Tooltip :content="fullscreen ? 'Vollbild beenden' : 'Vollbild öffnen'">
            <template #trigger>
              <UiButton variant="ghost" size="icon" :aria-label="fullscreen ? 'Vollbild beenden' : 'Vollbild öffnen'" @click="toggleFullscreen">
                <Minimize2 v-if="fullscreen" class="h-4 w-4" />
                <Maximize2 v-else class="h-4 w-4" />
              </UiButton>
            </template>
          </Tooltip>
        </template>
        <q-select
          v-if="monitorOptions.length > 1"
          v-model="selectedMonitor"
          :options="monitorOptions"
          dense
          dark
          outlined
          emit-value
          map-options
          label="Bildschirm"
          aria-label="Remote-Bildschirm auswählen"
          @update:model-value="selectMonitor"
        />
        <span v-if="frameResolution" class="remote-resolution">
          {{ frameResolution }}
        </span>
      </div>
      <UiButton
        v-if="connectionState === 'closed' || connectionState === 'error'"
        variant="ghost"
        @click="connect"
      >
        <RefreshCw class="h-4 w-4" /> Neu verbinden
      </UiButton>
      <UiButton v-else variant="ghost" class="remote-stop" @click="stopSession"
        ><Square class="h-4 w-4" /> Beenden</UiButton
      >
    </header>

    <main ref="stage" class="remote-stage">
      <canvas
        ref="canvas"
        tabindex="0"
        aria-label="Remote Desktop. Zum Steuern anklicken."
        @contextmenu.prevent
        @focus="focused = true"
        @blur="focused = false"
        @pointerdown="sendPointer"
        @pointermove="sendPointer"
        @pointerup="sendPointer"
        @pointercancel="sendPointer"
        @wheel.prevent="sendWheel"
        @keydown.prevent="sendKey"
        @keyup.prevent="sendKey"
      ></canvas>
      <div v-if="connectionState !== 'streaming'" class="remote-overlay">
        <q-spinner-dots
          v-if="connectionState === 'connecting'"
          color="primary"
          size="64px"
        />
        <Cast v-else class="remote-empty-icon" />
        <div class="text-subtitle1 q-mt-md">{{ overlayMessage }}</div>
      </div>
      <div v-else-if="!focused" class="remote-focus-hint">
        Zum Steuern in das Bild klicken
      </div>
    </main>
  </div>
</template>

<script setup>
import { computed, onBeforeUnmount, onMounted, ref } from "vue";
import { useMeta, useQuasar } from "quasar";
import { useRoute, useRouter } from "vue-router";
import { ArrowLeft, Cast, ClipboardCopy, ClipboardPaste, Keyboard, Maximize2, Minimize2, RefreshCw, Square } from "lucide-vue-next";
import Tooltip from "@/components/ui/Tooltip.vue";
import UiButton from "@/components/ui/Button.vue";
import {
  createAgentRemoteControlSession,
  fetchAgent,
  getAgentRemoteControlURL,
} from "@/api/agents";
import { fetchDashboardInfo } from "@/api/core";

const $q = useQuasar();
const { params } = useRoute();
const router = useRouter();
const canvas = ref(null);
const stage = ref(null);
const hostname = ref("");
const client = ref("");
const site = ref("");
const focused = ref(false);
const connectionState = ref("connecting");
const errorMessage = ref("");
const monitors = ref([]);
const selectedMonitor = ref(null);
const frameResolution = ref("");
const clipboardPullPending = ref(false);
const clipboardPushPending = ref(false);
const fullscreen = ref(false);
const shortcutOptions = [
  { name: "ctrl_shift_escape", label: "Ctrl+Shift+Esc" },
  { name: "alt_tab", label: "Alt+Tab" },
  { name: "alt_f4", label: "Alt+F4" },
  { name: "win_d", label: "Win+D" },
  { name: "win_r", label: "Win+R" },
  { name: "win_l", label: "Win+L" },
  { name: "ctrl_alt_end", label: "Ctrl+Alt+End" },
];
let socket;
let resizeObserver;
let stopped = false;
let frameNumber = -1;
let frameGeneration = 0;
let connectionAttempt = 0;
let pointerMoveFrame = 0;
let queuedPointerMove;
let resizeFrame = 0;

const statusKind = computed(() =>
  connectionState.value === "streaming"
    ? "online"
    : connectionState.value === "connecting"
      ? "unknown"
      : "offline",
);
const statusLabel = computed(
  () =>
    ({
      connecting: "Verbinde…",
      streaming: "Verbunden",
      closed: "Beendet",
      error: "Fehler",
    })[connectionState.value],
);
const overlayMessage = computed(() =>
  connectionState.value === "connecting"
    ? "Verbinde mit dem Go-Agent…"
    : connectionState.value === "error"
      ? errorMessage.value || "Verbindung fehlgeschlagen"
      : "Remote-Sitzung beendet",
);
const monitorOptions = computed(() =>
  monitors.value.map((monitor) => ({
    value: monitor.id,
    label: `${monitor.name} · ${monitor.width}×${monitor.height}${monitor.primary ? " · Primär" : ""}`,
  })),
);

onMounted(async () => {
  try {
    const [{ dark_mode, loading_bar_color }, agent] = await Promise.all([
      fetchDashboardInfo(),
      fetchAgent(params.agent_id),
    ]);
    $q.dark.set(dark_mode);
    $q.loadingBar.setDefaults({ color: loading_bar_color });
    hostname.value = agent?.hostname || "";
    client.value = agent?.client || agent?.client_name || "";
    site.value = agent?.site || agent?.site_name || "";
    useMeta({ title: `${hostname.value || "Remote Desktop"} | Take Control` });
    resizeObserver = new ResizeObserver(sendResize);
    resizeObserver.observe(stage.value);
    document.addEventListener("fullscreenchange", syncFullscreen);
    connect();
  } catch {
    fail("Remote-Desktop konnte nicht geladen werden.");
  }
});

onBeforeUnmount(() => {
  stopped = true;
  connectionAttempt++;
  resizeObserver?.disconnect();
  document.removeEventListener("fullscreenchange", syncFullscreen);
  closeSocket(true);
});

async function connect() {
  const attempt = ++connectionAttempt;
  closeSocket(false);
  stopped = false;
  frameNumber = -1;
  frameGeneration++;
  monitors.value = [];
  selectedMonitor.value = null;
  frameResolution.value = "";
  clearClipboardPending();
  errorMessage.value = "";
  connectionState.value = "connecting";
  try {
    const { session_id } = await createAgentRemoteControlSession(
      params.agent_id,
    );
    if (stopped || attempt !== connectionAttempt) return;
    if (
      typeof session_id !== "string" ||
      !session_id ||
      session_id.length > 128
    )
      throw new Error("invalid remote session");
    socket = new WebSocket(
      getAgentRemoteControlURL(params.agent_id, session_id),
    );
    socket.onopen = () => send({ action: "start", ...viewport() });
    socket.onmessage = ({ data }) => receive(data, attempt);
    socket.onerror = () => {
      if (attempt === connectionAttempt)
        fail("Der Go-Agent ist nicht erreichbar.");
    };
    socket.onclose = () => {
      clearClipboardPending();
      if (attempt === connectionAttempt && connectionState.value !== "error")
        connectionState.value = "closed";
    };
  } catch {
    if (attempt === connectionAttempt)
      fail("Remote-Sitzung konnte nicht erstellt werden.");
  }
}

function receive(payload, attempt) {
  if (attempt !== connectionAttempt) return;
  try {
    const message = JSON.parse(payload);
    if (message.action === "frame")
      drawFrame(message, attempt, frameGeneration);
    else if (message.action === "ready") {
      setMonitors(message.monitors, message.selected_monitor);
      connectionState.value = "streaming";
    } else if (message.action === "clipboard")
      receiveClipboard(message.text);
    else if (message.action === "status" && message.state === "clipboard") {
      clipboardPushPending.value = false;
      $q.notify({ type: "positive", message: "Zwischenablage wurde übertragen." });
    } else if (message.action === "status" && message.message)
      errorMessage.value = message.message;
    else if (message.action === "error") {
      clearClipboardPending();
      if (
        message.code === "clipboard_unavailable" ||
        message.code === "invalid_clipboard" ||
        message.code === "unsupported_shortcut" ||
        message.code === "unsupported_secure_attention"
      )
        $q.notify({ type: "negative", message: message.message || "Remote-Aktion wird nicht unterstützt." });
      else fail(message.message || "Remote-Sitzung fehlgeschlagen");
    } else if (message.action === "end") closeSocket(false);
  } catch {
    fail("Ungültige Antwort vom Remote-Server.");
  }
}

async function receiveClipboard(text) {
  clipboardPullPending.value = false;
  if (!validClipboardText(text)) {
    $q.notify({ type: "negative", message: "Ungültige Remote-Zwischenablage." });
    return;
  }
  try {
    await navigator.clipboard.writeText(text);
    $q.notify({ type: "positive", message: "Remote-Zwischenablage wurde lokal kopiert." });
  } catch {
    $q.notify({ type: "negative", message: "Browserzugriff auf die Zwischenablage wurde verweigert." });
  }
}

function pullClipboard() {
  if (connectionState.value !== "streaming" || clipboardPullPending.value) return;
  clipboardPullPending.value = true;
  if (!send({ action: "clipboard", operation: "pull" }))
    clipboardPullPending.value = false;
}

async function pushClipboard() {
  if (connectionState.value !== "streaming" || clipboardPushPending.value) return;
  clipboardPushPending.value = true;
  try {
    const text = await navigator.clipboard.readText();
    if (!validClipboardText(text)) {
      $q.notify({ type: "negative", message: "Die Zwischenablage enthält ungültigen oder zu großen Text." });
      clipboardPushPending.value = false;
      return;
    }
    if (!send({ action: "clipboard", operation: "push", text }))
      clipboardPushPending.value = false;
  } catch {
    clipboardPushPending.value = false;
    $q.notify({ type: "negative", message: "Browserzugriff auf die Zwischenablage wurde verweigert." });
  }
}

function validClipboardText(text) {
  return (
    typeof text === "string" &&
    new TextEncoder().encode(text).length <= 64 * 1024 &&
    !/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f-\u009f]/.test(text)
  );
}

function sendShortcut(name) {
  if (
    connectionState.value === "streaming" &&
    shortcutOptions.some((shortcut) => shortcut.name === name)
  )
    send({ action: "shortcut", name });
}

async function toggleFullscreen() {
  try {
    if (document.fullscreenElement === stage.value) await document.exitFullscreen();
    else await stage.value?.requestFullscreen();
  } catch {
    $q.notify({ type: "negative", message: "Vollbildmodus konnte nicht geändert werden." });
  }
}

function syncFullscreen() {
  fullscreen.value = document.fullscreenElement === stage.value;
}

function clearClipboardPending() {
  clipboardPullPending.value = false;
  clipboardPushPending.value = false;
}

function setMonitors(value, selected) {
  if (!Array.isArray(value)) return;
  monitors.value = value
    .filter(
      (monitor) =>
        monitor &&
        Number.isInteger(monitor.id) &&
        monitor.id >= -1 &&
        monitor.id <= 63 &&
        typeof monitor.name === "string" &&
        monitor.name.length > 0 &&
        monitor.name.length <= 128 &&
        Number.isInteger(monitor.width) &&
        monitor.width >= 1 &&
        monitor.width <= 16384 &&
        Number.isInteger(monitor.height) &&
        monitor.height >= 1 &&
        monitor.height <= 16384,
    )
    .slice(0, 64);
  selectedMonitor.value = monitors.value.some(({ id }) => id === selected)
    ? selected
    : (monitors.value[0]?.id ?? null);
}

function selectMonitor(monitorID) {
  if (!monitors.value.some(({ id }) => id === monitorID)) return;
  frameNumber = -1;
  frameGeneration++;
  frameResolution.value = "";
  send({ action: "display", monitor_id: monitorID, ...viewport() });
}

function drawFrame({ mime, data, seq }, attempt, generation) {
  if (
    !/^image\/(jpeg|png)$/.test(mime) ||
    typeof data !== "string" ||
    data.length > 480 * 1024 ||
    !Number.isSafeInteger(seq) ||
    seq <= frameNumber
  )
    return;
  frameNumber = seq;
  const image = new Image();
  image.onload = () => {
    if (
      attempt !== connectionAttempt ||
      generation !== frameGeneration ||
      seq !== frameNumber ||
      !canvas.value
    )
      return;
    if (
      image.naturalWidth < 1 ||
      image.naturalWidth > 16384 ||
      image.naturalHeight < 1 ||
      image.naturalHeight > 16384 ||
      image.naturalWidth * image.naturalHeight > 7680 * 4320
    ) {
      fail("Remote-Bild hat ungültige Abmessungen.");
      return;
    }
    canvas.value.width = image.naturalWidth;
    canvas.value.height = image.naturalHeight;
    canvas.value.getContext("2d").drawImage(image, 0, 0);
    frameResolution.value = `${image.naturalWidth}×${image.naturalHeight}`;
    connectionState.value = "streaming";
  };
  image.onerror = () => {
    if (attempt === connectionAttempt && generation === frameGeneration)
      fail("Remote-Bild konnte nicht angezeigt werden.");
  };
  image.src = `data:${mime};base64,${data}`;
}

function viewport() {
  const rect = stage.value?.getBoundingClientRect();
  return {
    width: Math.min(
      7680,
      Math.max(1, Math.round(rect?.width || window.innerWidth)),
    ),
    height: Math.min(
      4320,
      Math.max(1, Math.round(rect?.height || window.innerHeight - 48)),
    ),
    dpr: Math.min(4, Math.max(0.5, window.devicePixelRatio || 1)),
  };
}
function sendResize() {
  if (resizeFrame) return;
  resizeFrame = requestAnimationFrame(() => {
    resizeFrame = 0;
    send({ action: "resize", ...viewport() });
  });
}
function sendPointer(event) {
  if (event.type === "pointerdown") {
    canvas.value.focus();
    canvas.value.setPointerCapture(event.pointerId);
  }
  if (event.type !== "pointermove") cancelPointerMove();
  if (document.activeElement !== canvas.value) return;
  const rect = canvas.value.getBoundingClientRect();
  if (!rect.width || !rect.height) return;
  const message = {
    action: "input",
    event: {
      type: "pointer",
      event: event.type === "pointercancel" ? "pointerup" : event.type,
      x: Math.min(1, Math.max(0, (event.clientX - rect.left) / rect.width)),
      y: Math.min(1, Math.max(0, (event.clientY - rect.top) / rect.height)),
      button: event.button,
      buttons: event.buttons,
    },
  };
  if (event.type === "pointermove") {
    queuedPointerMove = message;
    if (!pointerMoveFrame)
      pointerMoveFrame = requestAnimationFrame(() => {
        pointerMoveFrame = 0;
        const queued = queuedPointerMove;
        queuedPointerMove = undefined;
        if (queued) send(queued);
      });
    return;
  }
  send(message);
  if (
    (event.type === "pointerup" || event.type === "pointercancel") &&
    canvas.value.hasPointerCapture(event.pointerId)
  )
    canvas.value.releasePointerCapture(event.pointerId);
}
function cancelPointerMove() {
  queuedPointerMove = undefined;
  if (pointerMoveFrame) cancelAnimationFrame(pointerMoveFrame);
  pointerMoveFrame = 0;
}
function cancelAnimationWork() {
  cancelPointerMove();
  if (resizeFrame) cancelAnimationFrame(resizeFrame);
  resizeFrame = 0;
}
function sendWheel(event) {
  if (focused.value)
    send({
      action: "input",
      event: {
        type: "wheel",
        deltaX: event.deltaX,
        deltaY: event.deltaY,
        deltaMode: event.deltaMode,
      },
    });
}
function sendKey(event) {
  if (focused.value)
    send({
      action: "input",
      event: {
        type: "key",
        event: event.type,
        key: event.key,
        code: event.code,
        repeat: event.repeat,
        altKey: event.altKey,
        ctrlKey: event.ctrlKey,
        metaKey: event.metaKey,
        shiftKey: event.shiftKey,
      },
    });
}
function send(message) {
  if (socket?.readyState !== WebSocket.OPEN) return false;
  try {
    socket.send(JSON.stringify(message));
    return true;
  } catch {
    return false;
  }
}
function fail(message) {
  clearClipboardPending();
  errorMessage.value = message;
  connectionState.value = "error";
  closeSocket(false);
}
function stopSession() {
  stopped = true;
  connectionAttempt++;
  closeSocket(true);
  connectionState.value = "closed";
}
function closeSocket(notifyAgent) {
  clearClipboardPending();
  cancelAnimationWork();
  const activeSocket = socket;
  socket = undefined;
  if (!activeSocket) return;
  if (notifyAgent && activeSocket.readyState === WebSocket.OPEN)
    activeSocket.send(JSON.stringify({ action: "stop" }));
  activeSocket.onclose = null;
  activeSocket.onerror = null;
  activeSocket.onopen = null;
  activeSocket.onmessage = null;
  activeSocket.close();
}
function goBack() {
  if (window.history.length > 1) router.back();
  else router.push({ name: "Dashboard" });
}
</script>

<style scoped>
.remote-root {
  min-height: 100vh;
  background: #0f1217;
  color: #fff;
}
.remote-bar {
  height: 48px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 1rem;
  padding: 0 0.5rem;
  background: linear-gradient(90deg, #14141d, #3c1224);
  border-bottom: 1px solid rgba(224, 181, 148, 0.18);
}
.remote-identity {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  min-width: 0;
}
.remote-icon {
  color: #e0b594;
  flex: none;
}
.remote-hostname {
  font-weight: 600;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.remote-meta {
  color: rgba(255, 255, 255, 0.55);
  font-size: 0.72rem;
  text-transform: uppercase;
}
.remote-status {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  padding: 0.25rem 0.85rem;
  border: 1px solid rgba(255, 255, 255, 0.12);
  border-radius: 999px;
  font-size: 0.78rem;
  text-transform: uppercase;
}
.remote-status span {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: currentColor;
}
.remote-status--online {
  color: #6fd99b;
}
.remote-status--offline {
  color: #ffb674;
}
.remote-status--unknown {
  color: #e0b594;
}
.remote-display-tools {
  display: flex;
  align-items: center;
  gap: 0.75rem;
  margin-left: auto;
}
.remote-display-tools :deep(.q-field) {
  min-width: 250px;
}
.remote-resolution {
  color: rgba(255, 255, 255, 0.7);
  font-family: "JetBrains Mono Variable", monospace;
  font-size: 0.75rem;
  white-space: nowrap;
}
.remote-stop:hover {
  background: rgba(201, 42, 79, 0.18) !important;
}
.remote-stage {
  position: relative;
  height: calc(100vh - 48px);
  display: flex;
  align-items: center;
  justify-content: center;
  overflow: hidden;
}
.remote-stage:fullscreen {
  height: 100vh;
  background: #0f1217;
}
.remote-stage canvas {
  display: block;
  max-width: 100%;
  max-height: 100%;
  width: auto;
  height: auto;
  outline: none;
}
.remote-stage canvas:focus {
  box-shadow: inset 0 0 0 2px rgba(224, 181, 148, 0.6);
}
.remote-overlay {
  position: absolute;
  inset: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  color: #9e9e9e;
  background: #0f1217;
}
.remote-empty-icon {
  width: 40px;
  height: 40px;
  color: #64748b;
}
.remote-focus-hint {
  position: absolute;
  bottom: 1rem;
  padding: 0.35rem 0.75rem;
  border-radius: 999px;
  background: rgba(0, 0, 0, 0.7);
  color: #ddd;
  font-size: 0.8rem;
  pointer-events: none;
}
</style>
