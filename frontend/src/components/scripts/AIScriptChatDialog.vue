<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide" persistent>
    <Card style="width: 700px; max-width: 90vw">
      <div class="flex items-center gap-2 px-4 py-2 min-h-10 text-sm bg-transparent text-foreground">
        <Sparkles class="h-4 w-4" />
        <span class="text-base font-semibold tracking-tight">
          AI Script Assistant
        </span>
        <span class="text-xs text-muted-foreground ml-1">
          · {{ providerLabel }}
        </span>
        <div class="flex-1 min-w-0" />
        <UiButton variant="ghost" size="icon" aria-label="Close" @click="onDialogHide">
          <X class="h-4 w-4" />
        </UiButton>
      </div>
      <Separator />

      <q-scroll-area
        ref="scrollArea"
        style="height: 50vh"
        class="p-2"
      >
        <div v-if="!history.length" class="text-grey-6 p-4 text-center">
          Beschreib was das Skript machen soll, z.B. "prüfe ob der Dienst
          Spooler läuft und starte ihn falls nicht".
          <div v-if="currentCode?.trim()" class="mt-2">
            Der bestehende Code im Editor wird als Kontext mitgeschickt, z.B.
            "füge Fehlerbehandlung hinzu" oder "mach das robuster".
          </div>
        </div>
        <q-chat-message
          v-for="(msg, idx) in history"
          :key="idx"
          :text="[msg.content]"
          :sent="msg.role === 'user'"
          :bg-color="msg.role === 'user' ? 'primary' : 'grey-3'"
          :text-color="msg.role === 'user' ? 'white' : 'black'"
        >
          <template v-if="msg.role === 'assistant'" v-slot:stamp>
            <UiButton variant="ghost" size="sm" @click="insert(msg.content)">In Editor übernehmen</UiButton>
            <UiButton variant="ghost" size="sm" v-if="idx === history.length - 1" :disable="loading" @click="regenerate"><RefreshCw class="h-4 w-4" />Neu generieren</UiButton>
          </template>
        </q-chat-message>
        <q-inner-loading :showing="loading" color="primary" />
      </q-scroll-area>

      <CardContent>
        <q-input
          v-model="prompt"
          outlined
          dense
          autofocus
          :disable="loading"
          placeholder="Was soll das Skript tun oder wie soll es geändert werden?"
          @keyup.enter="send"
        >
          <template v-slot:after>
            <UiButton variant="ghost" size="icon" aria-label="send" :disable="loading || !prompt.trim()" @click="send"><Send class="h-4 w-4" /></UiButton>
          </template>
        </q-input>
      </CardContent>
    </Card>
  </q-dialog>
</template>

<script setup lang="ts">
import { ref, computed, nextTick } from "vue";
import { useDialogPluginComponent } from "quasar";
import { Sparkles, X } from "lucide-vue-next";
import { generateScript } from "@/api/core";
import UiButton from "@/components/ui/Button.vue";
import { useConfigStore } from "@/stores";
import Separator from "@/components/ui/Separator.vue";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";

const props = defineProps<{
  language: string;
  currentCode?: string;
  onInsert: (code: string) => void;
}>();

defineEmits([...useDialogPluginComponent.emits]);
const { dialogRef, onDialogHide } = useDialogPluginComponent();
const providerLabel = computed(() =>
  useConfigStore().aiProvider === "minimax" ? "MiniMax" : "OpenAI",
);

interface ChatMessage {
  role: "system" | "user" | "assistant";
  content: string;
}

const history = ref<ChatMessage[]>([]);
const prompt = ref("");
const loading = ref(false);
const scrollArea = ref();

function stripThinking(content: string): string {
  // MiniMax's reasoning models prepend a <think>...</think> block by
  // default; it's not useful in the chat transcript or the inserted code
  return content.replace(/<think>[\s\S]*?<\/think>/gi, "").trim();
}

function extractCode(content: string): string {
  const cleaned = stripThinking(content);
  const match = cleaned.match(/```[a-zA-Z0-9]*\n([\s\S]*?)```/);
  return match ? match[1].trim() : cleaned;
}

function insert(content: string) {
  props.onInsert(extractCode(content));
}

async function scrollToBottom() {
  await nextTick();
  scrollArea.value?.setScrollPercentage("vertical", 1);
}

function systemMessage(): ChatMessage {
  const base = `You are a helpful assistant that writes ${props.language} scripts for Tactical RMM. Respond with the script in a single code block and nothing else unless asked to explain.`;
  const code = props.currentCode?.trim();
  return {
    role: "system",
    content: code
      ? `${base}\n\nThe script currently in the editor is:\n\`\`\`${props.language}\n${code}\n\`\`\`\nWhen the user asks to change, fix, or extend "it"/"this"/"the script", modify the code above rather than starting from scratch.`
      : base,
  };
}

async function requestCompletion() {
  loading.value = true;
  scrollToBottom();

  try {
    const completion = await generateScript({
      messages: [systemMessage(), ...history.value],
    });
    history.value.push({ role: "assistant", content: stripThinking(completion) });
  } catch (e) {
    // the global axios interceptor already surfaces the API's error message
    console.error(e);
  }

  loading.value = false;
  scrollToBottom();
}

async function send() {
  if (!prompt.value.trim()) return;
  history.value.push({ role: "user", content: prompt.value });
  prompt.value = "";
  await requestCompletion();
}

async function regenerate() {
  if (loading.value || history.value.at(-1)?.role !== "assistant") return;
  history.value.pop();
  await requestCompletion();
}
</script>
