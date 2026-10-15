<template>
    <Card class="qdt-ai-chat-card">
        <q-splitter
          v-model="splitter"
          unit="px"
          :limits="[240, 400]"
          class="qdt-ai-chat-splitter"
        >
            <!-- Sidebar: sessions -->       <template v-slot:before>
            <div class="qdt-ai-chat-sidebar column">
              <div class="row items-center q-pa-sm">
                <span class="text-subtitle2 text-weight-medium">Sessions</span>
                <q-space />
                <Tooltip :content="&quot;New session&quot;">
                  <template #trigger>
                  <UiButton variant="ghost" size="icon" aria-label="add" @click="newSession"><Plus class="h-4 w-4" /></UiButton>
                  </template>
                </Tooltip>
              </div>
              <q-separator />
              <q-scroll-area class="col">
                <q-list dense padding>
                  <q-item
                    v-for="session in sessions"
                    :key="session.id"
                    clickable
                    :active="session.id === sessionId"
                    active-class="qdt-ai-chat-session-active"
                    @click="selectSession(session)"
                  >
                    <q-item-section>
                      <q-item-label lines="1">
                        {{ session.title || "New chat" }}
                      </q-item-label>
                      <q-item-label caption lines="1">
                        {{ formatSessionDate(session.updated_at) }}
                      </q-item-label>
                    </q-item-section>
                    <q-item-section side>
                      <Tooltip :content="&quot;Delete session&quot;">
                        <template #trigger>
                        <UiButton variant="ghost" size="icon" aria-label="delete" @click.stop="deleteSession(session)"><Trash2 class="h-4 w-4" /></UiButton>
                        </template>
                      </Tooltip>
                    </q-item-section>
                  </q-item>
                  <q-item v-if="!sessions.length && !loadingSessions">
                    <q-item-section class="text-grey-6 text-caption">
                      No saved sessions yet.
                    </q-item-section>
                  </q-item>
                </q-list>
                <q-inner-loading :showing="loadingSessions" color="primary" />
              </q-scroll-area>
            </div>
          </template>

            <!-- Main chat area -->       <template v-slot:after>
            <div class="column fit">
                <!-- Header -->           <CardContent class="qdt-ai-chat-header row items-center">
                <div class="row items-center">
                  <Bot class="h-4 w-4 q-mr-sm text-primary" />
                  <span class="text-h6 text-weight-medium">AI Assistant</span>
                  <span class="text-caption q-ml-sm text-grey-6">
                    · {{ providerLabel }}
                  </span>
                </div>
                <q-space />
                <Tooltip :content="&quot;Close&quot;">
                  <template #trigger>
                  <UiButton variant="ghost" size="icon" aria-label="close" @click="onDialogHide"><X class="h-4 w-4" /></UiButton>
                  </template>
                </Tooltip>
              </CardContent>
              <q-separator />

                <!-- Security notice -->           <q-banner class="qdt-ai-chat-banner" dense>
                <template v-slot:avatar>
                  <Shield class="text-amber-500" />
                </template>
                <div class="text-caption">
                  Data is processed externally by {{ providerLabel }}. Do not enter
                  passwords, API keys, personal data or sensitive endpoint information.
                  The assistant can read device state and will ask for confirmation
                  before any action that changes something.
                </div>
              </q-banner>

                <!-- Chat history -->           <q-scroll-area ref="scrollArea" class="qdt-ai-chat-scroll col">
                <div v-if="!history.length" class="qdt-ai-chat-empty">
                  <MessageSquare class="h-[48px] w-[48px]" />
                  <div class="text-h6 text-grey-6 q-mt-md">
                    How can I help you with QDT RMM?
                  </div>
                  <div class="text-caption text-grey-5 q-mt-xs q-px-lg">
                    Ask about agents, checks, automation, scripts or best practices. I
                    can read your fleet and suggest actions, but I will ask before
                    changing anything.
                  </div>
                  <div class="row q-gutter-sm q-mt-lg justify-center">
                    <q-chip
                      v-for="(suggestion, idx) in suggestions"
                      :key="idx"
                      clickable
                      color="primary"
                      text-color="white"
                      icon="lightbulb_outline"
                      @click="useSuggestion(suggestion)"
                    >
                      {{ suggestion }}
                    </q-chip>
                  </div>
                </div>

                <div v-else class="q-pa-md">
                  <q-chat-message
                    v-for="(msg, idx) in visibleHistory"
                    :key="idx"
                    :text="[msg.content]"
                    :sent="msg.role === 'user'"
                    :bg-color="messageBgColor(msg.role)"
                    :text-color="messageTextColor(msg.role)"
                    class="q-mb-sm"
                  >
                    <template v-slot:name>
                      <span class="text-caption text-weight-medium">
                        {{ msg.role === "user" ? "You" : "AI Assistant" }}
                      </span>
                    </template>
                    <template v-if="msg.role === 'assistant'" v-slot:stamp>
                      <UiButton variant="ghost" size="sm" @click="copyToClipboard(msg.content)"><Copy class="h-4 w-4" />Copy</UiButton>
                    </template>
                  </q-chat-message>

                    <!-- Executed tools -->               <div
                    v-for="(tool, idx) in executedTools"
                    :key="`tool-${idx}`"
                    class="q-mb-sm"
                  >
                    <Card class="qdt-tool-card">
                      <CardContent class="q-py-sm q-px-md">
                        <div class="row items-center">
                          <component :is="tool.outcome.ok ? 'check_circle' : 'error'" class="h-3 w-3 q-mr-sm" />
                          <span class="text-caption text-weight-medium">
                            {{ tool.name }}
                          </span>
                          <q-space />
                          <UiButton variant="ghost" size="icon" aria-label="expand_more" @click="tool.expanded = !tool.expanded"><ChevronDown class="h-4 w-4" /></UiButton>
                        </div>
                        <q-slide-transition>
                          <div v-show="tool.expanded">
                            <pre class="qdt-tool-json">{{ formatToolOutcome(tool) }}</pre>
                          </div>
                        </q-slide-transition>
                      </CardContent>
                    </Card>
                  </div>

                                                   
                  <div
                    v-for="(tool, idx) in pendingToolCalls"
                    :key="`pending-${idx}`"
                    class="q-mb-md"
                  >
                    <Card class="qdt-pending-tool-card">
                      <CardHeader class="q-py-sm q-px-md">
                        <div class="row items-center q-mb-sm">
                          <AlertTriangle class="h-3 w-3 text-amber-500 q-mr-sm" />
                          <span class="text-weight-medium">Confirmation required</span>
                        </div>
                        <p class="text-caption q-mb-sm">
                          {{ tool.description }}
                        </p>
                        <div class="text-caption text-grey-7 q-mb-sm">
                          Tool: <code>{{ tool.name }}</code>
                        </div>
                        <pre class="qdt-tool-json q-mb-sm">{{ formatArguments(tool.arguments) }}</pre>
                        <div class="row q-gutter-sm">
                          <UiButton variant="default" size="sm" :loading="loading && confirmingTool === tool" @click="confirmTool(tool)">Confirm and run</UiButton>
                          <UiButton variant="ghost" size="sm" @click="rejectTool(tool)">Cancel</UiButton>
                        </div>
                      </CardHeader>
                    </Card>
                  </div>
                </div>

                <q-inner-loading :showing="loading" color="primary" />
              </q-scroll-area>

                                   
              <q-separator />
              <CardFooter class="qdt-ai-chat-footer">
                <div class="row items-center q-gutter-sm">
                  <q-input
                    v-model="prompt"
                    outlined
                    dense
                    autogrow
                    :disable="loading || pendingToolCalls.length > 0"
                    :maxlength="MAX_MESSAGE_LENGTH"
                    placeholder="Type your question..."
                    class="col"
                    @keyup.enter.exact="send"
                  >
                    <template v-slot:hint>
                      <span :class="charsLeftClass">
                        {{ prompt.length }}/{{ MAX_MESSAGE_LENGTH }}
                      </span>
                    </template>
                  </q-input>
                  <UiButton variant="default" size="icon" aria-label="send" :disable="!canSend" :loading="loading" @click="send"><Send class="h-4 w-4" /></UiButton>
                </div>
                <div class="row justify-between items-center q-mt-sm">
                  <div class="text-caption text-grey-6">
                    Session: {{ shortSessionId }} · Messages: {{ history.length }}/{{ MAX_MESSAGES }}
                  </div>
                  <div class="row q-gutter-sm">
                    <UiButton variant="ghost" size="sm" :disable="!history.length || loading" @click="clearHistory"><Eraser class="h-4 w-4" />Clear history</UiButton>
                  </div>
                </div>
              </CardFooter>
            </div>
          </template>
        </q-splitter>
      </Card>
</template>

<script setup lang="ts">
import { notifyCreate } from "@/utils/notify";
import { ref, computed, nextTick, onMounted } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useQuasar, copyToClipboard, date } from "quasar";
import { useDialogComponent } from "@/composables/dialog";
import {
  sendChatMessage,
  fetchChatSessions,
  fetchChatSession,
  createChatSession,
  deleteChatSession,
  type ChatMessage,
  type ChatResponse,
  type PendingToolCall,
  type ExecutedTool,
  type AIChatSession,
} from "@/api/core";
import { useConfigStore } from "@/stores";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import { Bot, Shield, MessageSquare, AlertTriangle } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

const $q = useQuasar();

function generateSessionId(): string {
  return "xxxxxxxx-xxxx-4xxx-yxxx-xxxxxxxxxxxx".replace(/[xy]/g, (c) => {
    const r = (Math.random() * 16) | 0;
    const v = c === "x" ? r : (r & 0x3) | 0x8;
    return v.toString(16);
  });
}
defineEmits(["ok", "hide"]);
const { onDialogHide } = useDialogComponent();

const MAX_MESSAGE_LENGTH = 2000;
const MAX_MESSAGES = 50;
const MIN_SEND_INTERVAL_MS = 1000;

const providerLabel = computed(() =>
  useConfigStore().aiProvider === "minimax" ? "MiniMax" : "OpenAI",
);

const suggestions = [
  "List offline agents",
  "Show alerts from the last 24 hours",
  "Explain automated tasks",
  "Best practices for patching",
];

interface DisplayExecutedTool extends ExecutedTool {
  expanded?: boolean;
}

const splitter = ref(260);
const sessions = ref<AIChatSession[]>([]);
const loadingSessions = ref(false);
const history = ref<ChatMessage[]>([]);
const prompt = ref("");
const loading = ref(false);
const scrollArea = ref();
const sessionId = ref(generateSessionId());
const lastSentTimestamps = ref<number[]>([]);
const pendingToolCalls = ref<PendingToolCall[]>([]);
const executedTools = ref<DisplayExecutedTool[]>([]);
const confirmingTool = ref<PendingToolCall | null>(null);

const visibleHistory = computed(() =>
  history.value.filter((m) => m.role !== "system"),
);

const shortSessionId = computed(() => sessionId.value.slice(0, 8));

const charsLeftClass = computed(() => {
  const remaining = MAX_MESSAGE_LENGTH - prompt.value.length;
  return remaining < 200 ? "text-negative" : "text-grey-6";
});

function isRateLimited(): boolean {
  const now = Date.now();
  lastSentTimestamps.value = lastSentTimestamps.value.filter(
    (ts) => now - ts < 60000,
  );
  if (lastSentTimestamps.value.length >= 20) {
    notifyCreate({
      type: "warning",
      message: "Rate limit reached: max 20 messages per minute.",
      timeout: 4000,
    });
    return true;
  }
  const lastSent = lastSentTimestamps.value.at(-1);
  if (lastSent && now - lastSent < MIN_SEND_INTERVAL_MS) {
    notifyCreate({
      type: "warning",
      message: "Please wait a moment before sending another message.",
      timeout: 2000,
    });
    return true;
  }
  return false;
}

const canSend = computed(() => {
  return (
    prompt.value.trim().length > 0 &&
    prompt.value.length <= MAX_MESSAGE_LENGTH &&
    history.value.length < MAX_MESSAGES &&
    !loading.value &&
    pendingToolCalls.value.length === 0
  );
});

function messageBgColor(role: string): string {
  if (role === "user") return "primary";
  return $q.dark.isActive ? "grey-9" : "grey-3";
}

function messageTextColor(role: string): string {
  if (role === "user") return "white";
  return $q.dark.isActive ? "white" : "black";
}

function stripThinking(content: string): string {
  return content.replace(/<think>[\s\S]*?<\/think>/gi, "").trim();
}

function formatSessionDate(value: string): string {
  return date.formatDate(value, "MMM D, HH:mm");
}

async function scrollToBottom() {
  await nextTick();
  scrollArea.value?.setScrollPercentage("vertical", 1);
}

async function loadSessions() {
  loadingSessions.value = true;
  try {
    sessions.value = await fetchChatSessions();
  } catch (e) {
    console.error(e);
  }
  loadingSessions.value = false;
}

async function selectSession(session: AIChatSession) {
  if (loading.value) return;
  loading.value = true;
  try {
    const full = await fetchChatSession(session.id);
    sessionId.value = full.id;
    history.value = full.messages.map((m) => ({
      role: m.role,
      content: m.content,
    }));
    executedTools.value = [];
    pendingToolCalls.value = [];
  } catch (e) {
    console.error(e);
  }
  loading.value = false;
  await scrollToBottom();
}

async function newSession() {
  if (loading.value || loadingSessions.value) return;
  loadingSessions.value = true;
  try {
    const session = await createChatSession();
    sessions.value.unshift(session);
    sessionId.value = session.id;
    history.value = [];
    executedTools.value = [];
    pendingToolCalls.value = [];
    prompt.value = "";
  } catch (e) {
    console.error(e);
  }
  loadingSessions.value = false;
}

async function deleteSession(session: AIChatSession) {
  if (loadingSessions.value) return;
  loadingSessions.value = true;
  try {
    await deleteChatSession(session.id);
    sessions.value = sessions.value.filter((s) => s.id !== session.id);
    if (session.id === sessionId.value) {
      await newSession();
    }
  } catch (e) {
    console.error(e);
  }
  loadingSessions.value = false;
}

function useSuggestion(suggestion: string) {
  prompt.value = suggestion;
}

function clearHistory() {
  history.value = [];
  executedTools.value = [];
  pendingToolCalls.value = [];
}

function formatArguments(args: Record<string, unknown>): string {
  return JSON.stringify(args, null, 2);
}

function formatToolOutcome(tool: DisplayExecutedTool): string {
  return JSON.stringify(
    {
      arguments: tool.arguments,
      outcome: tool.outcome,
    },
    null,
    2,
  );
}

function handleResponse(response: ChatResponse) {
  pendingToolCalls.value = response.pending_tool_calls || [];

  const newExecuted = (response.executed_tools || []).map((t) => ({
    ...t,
    expanded: false,
  }));
  if (newExecuted.length > 0) {
    executedTools.value.push(...newExecuted);
  }

  if (response.message) {
    history.value.push({
      role: "assistant",
      content: stripThinking(response.message),
    });
  }

  if (response.session_id) {
    sessionId.value = response.session_id;
    // Refresh session list so the new/updated session appears
    loadSessions();
  }
}

async function send() {
  if (!canSend.value) return;
  if (isRateLimited()) return;

  const text = prompt.value.trim();
  history.value.push({ role: "user", content: text });
  prompt.value = "";
  lastSentTimestamps.value.push(Date.now());
  await requestCompletion();
}

async function requestCompletion(confirmedTool?: PendingToolCall) {
  loading.value = true;
  await scrollToBottom();

  try {
    const response = await sendChatMessage({
      messages: history.value,
      session_id: sessionId.value,
      stream: false,
      confirmed_tool: confirmedTool,
    });
    handleResponse(response);
  } catch (e) {
    console.error(e);
  }

  loading.value = false;
  confirmingTool.value = null;
  await scrollToBottom();
}

async function confirmTool(tool: PendingToolCall) {
  confirmingTool.value = tool;
  pendingToolCalls.value = pendingToolCalls.value.filter((t) => t !== tool);
  await requestCompletion(tool);
}

function rejectTool(tool: PendingToolCall) {
  pendingToolCalls.value = pendingToolCalls.value.filter((t) => t !== tool);
  history.value.push({
    role: "assistant",
    content: "The action was cancelled by the user.",
  });
}

onMounted(() => {
  loadSessions();
});
</script>

<style scoped>
.qdt-ai-chat-card {
  width: 1100px;
  max-width: 95vw;
  height: 85vh;
  max-height: 900px;
  border-radius: 16px;
  overflow: hidden;
  display: flex;
  flex-direction: column;
}

.qdt-ai-chat-splitter {
  flex: 1;
  min-height: 0;
}

.qdt-ai-chat-sidebar {
  height: 100%;
  background: rgba(0, 0, 0, 0.02);
}

body.body--dark .qdt-ai-chat-sidebar {
  background: rgba(255, 255, 255, 0.03);
}

.qdt-ai-chat-session-active {
  background: rgba($primary, 0.12);
  color: $primary;
}

body.body--dark .qdt-ai-chat-session-active {
  background: rgba($primary, 0.2);
}

.qdt-ai-chat-header {
  padding: 0.75rem 1rem;
  min-height: 56px;
}

.qdt-ai-chat-banner {
  background: rgba($warning, 0.08);
}

body.body--dark .qdt-ai-chat-banner {
  background: rgba($warning, 0.1);
}

.qdt-ai-chat-scroll {
  flex: 1;
  min-height: 0;
}

.qdt-ai-chat-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  height: 100%;
  text-align: center;
  padding: 2rem;
}

.qdt-tool-card,
.qdt-pending-tool-card {
  border-radius: 8px;
  background: rgba(0, 0, 0, 0.02);
}

body.body--dark .qdt-tool-card,
body.body--dark .qdt-pending-tool-card {
  background: rgba(255, 255, 255, 0.04);
}

.qdt-pending-tool-card {
  border-left: 4px solid $warning;
}

.qdt-tool-json {
  margin: 0;
  padding: 0.5rem;
  font-size: 0.75rem;
  background: rgba(0, 0, 0, 0.04);
  border-radius: 4px;
  overflow-x: auto;
  white-space: pre-wrap;
  word-break: break-word;
}

body.body--dark .qdt-tool-json {
  background: rgba(0, 0, 0, 0.2);
}

.qdt-ai-chat-footer {
  padding: 0.75rem 1rem;
}

.qdt-ai-chat-footer :deep(.q-field__control) {
  border-radius: 12px;
}
</style>
