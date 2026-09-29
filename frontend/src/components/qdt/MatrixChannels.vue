<template>
  <div class="space-y-6 p-4">
    <!-- Header -->
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div>
        <h2 class="text-lg font-semibold tracking-tight">Matrix-Kanäle</h2>
        <p class="text-sm text-muted-foreground">
          Matrix-Kanäle in Alarmvorlagen oder bei einzelnen SNMP-Geräten
          auswählen. Alarm und Entwarnung werden einmal pro Ereignis gesendet.
        </p>
      </div>
      <Button variant="brand" size="sm" @click="edit()">
        <Plus class="h-4 w-4" /> Kanal hinzufügen
      </Button>
    </div>

    <div
      class="flex items-start gap-2 rounded-md border border-border bg-muted/40 p-3 text-xs text-muted-foreground"
    >
      <Info class="mt-0.5 h-3.5 w-3.5 shrink-0" />
      <p>
        Direktversand unterstützt unverschlüsselte Räume. Verschlüsselte Räume
        werden erkannt und der Versand wird blockiert. Der Bot muss Mitglied des
        Raums sein.
      </p>
    </div>

    <div
      v-if="error"
      class="flex items-start gap-2 rounded-md border border-destructive/50 bg-destructive/10 p-3 text-sm text-destructive"
      role="alert"
    >
      <AlertCircle class="mt-0.5 h-4 w-4 shrink-0" />
      <p>{{ error }}</p>
    </div>

    <Progress v-if="loading" :model-value="50" class="w-full" />

    <!-- Channel list -->
    <Card v-if="!loading && channels.length">
      <CardContent class="divide-y divide-border p-0">
        <div
          v-for="channel in channels"
          :key="channel.id"
          class="flex items-center gap-3 px-4 py-3"
        >
          <div class="min-w-0 flex-1 space-y-0.5">
            <div class="flex items-center gap-2">
              <p class="truncate text-sm font-medium">{{ channel.name }}</p>
              <Badge :variant="channel.enabled ? 'success' : 'outline'">
                {{ channel.enabled ? "Aktiv" : "Deaktiviert" }}
              </Badge>
            </div>
            <p class="font-mono text-xs text-muted-foreground">
              {{ channel.room_id }} · {{ channel.homeserver }}
            </p>
          </div>

          <div class="flex items-center gap-1">
            <Button
              variant="ghost"
              size="icon"
              aria-label="Kanal bearbeiten"
              @click="edit(channel)"
            >
              <Pencil class="h-4 w-4" />
            </Button>
            <Button
              variant="outline"
              size="sm"
              :disabled="testing === channel.id"
              @click="test(channel)"
            >
              <Loader2 v-if="testing === channel.id" class="h-3.5 w-3.5 animate-spin" />
              <Send v-else class="h-3.5 w-3.5" />
              Test
            </Button>
            <Button variant="ghost" size="sm" @click="history(channel)">
              <History class="h-3.5 w-3.5" /> Status
            </Button>
          </div>
        </div>
      </CardContent>
    </Card>

    <Card v-else-if="!loading" class="border-dashed">
      <CardContent class="py-8 text-center text-sm text-muted-foreground">
        Noch keine Matrix-Kanäle eingerichtet.
      </CardContent>
    </Card>

    <!-- Edit dialog -->
    <Dialog v-model:open="editing" :title="form.id ? 'Kanal bearbeiten' : 'Matrix-Kanal hinzufügen'">
      <form class="space-y-4" @submit.prevent="save">
        <div class="space-y-1.5">
          <UiLabel for="mx-name">Name</UiLabel>
          <UiInput id="mx-name" v-model="form.name" required maxlength="120" />
        </div>
        <div class="space-y-1.5">
          <UiLabel for="mx-homeserver">Homeserver</UiLabel>
          <UiInput id="mx-homeserver" v-model="form.homeserver" required placeholder="https://matrix.example.org" />
        </div>
        <div class="space-y-1.5">
          <UiLabel for="mx-room">Raum-ID</UiLabel>
          <UiInput id="mx-room" v-model="form.room_id" required placeholder="!raum:example.org" />
          <p class="text-xs text-muted-foreground">Kein Raum-Alias verwenden.</p>
        </div>
        <div class="space-y-1.5">
          <UiLabel for="mx-token">Schlüsselname (kein Bot-Token)</UiLabel>
          <UiInput id="mx-token" v-model="form.token_key" required maxlength="25" />
          <p class="text-xs text-muted-foreground">
            Nur den Schlüsselnamen eintragen, z. B. matrix_bot_token. Token im
            globalen Schlüsselspeicher hinterlegen.
          </p>
        </div>
        <div class="space-y-1.5">
          <UiLabel>Schweregrade</UiLabel>
          <div class="flex flex-wrap gap-2">
            <Badge
              v-for="opt in severityOptions"
              :key="opt.value"
              :variant="
                form.severities?.includes(opt.value) ? 'default' : 'outline'
              "
              class="cursor-pointer"
              role="button"
              :tabindex="0"
              @click="toggleSeverity(opt.value)"
              @keydown.enter.prevent="toggleSeverity(opt.value)"
            >
              {{ opt.label }}
            </Badge>
          </div>
          <p v-if="!form.severities?.length" class="text-xs text-destructive">
            Mindestens einen Schweregrad auswählen
          </p>
        </div>
        <div class="flex flex-col gap-3 rounded-md border border-border p-3">
          <label class="flex cursor-pointer items-center gap-3">
            <input
              v-model="form.send_resolved"
              type="checkbox"
              class="h-4 w-4 rounded border-input text-brand focus:ring-2 focus:ring-ring focus:ring-offset-2"
            />
            <span class="text-sm font-medium">Entwarnungen senden</span>
          </label>
          <label class="flex cursor-pointer items-center gap-3">
            <input
              v-model="form.enabled"
              type="checkbox"
              class="h-4 w-4 rounded border-input text-brand focus:ring-2 focus:ring-ring focus:ring-offset-2"
            />
            <span class="text-sm font-medium">Kanal aktivieren</span>
          </label>
        </div>
        <div
          v-if="saveError"
          class="rounded-md border border-destructive/50 bg-destructive/10 p-3 text-sm text-destructive"
          role="alert"
        >
          {{ saveError }}
        </div>
        <DialogFooter>
          <Button variant="ghost" type="button" @click="editing = false">
            Abbrechen
          </Button>
          <Button variant="brand" type="submit" :disabled="saving">
            <Loader2 v-if="saving" class="h-4 w-4 animate-spin" />
            <span>Speichern</span>
          </Button>
        </DialogFooter>
      </form>
    </Dialog>

    <!-- History dialog -->
    <Dialog v-model:open="showHistory" :title="`Versandstatus · ${historyName}`">
      <div v-if="deliveries.length" class="divide-y divide-border">
        <div
          v-for="item in deliveries"
          :key="item.id"
          class="space-y-0.5 py-3 first:pt-0 last:pb-0"
        >
          <p class="text-sm font-medium">Alert #{{ item.alert_id }} · {{ item.event }}</p>
          <p class="font-mono text-xs text-muted-foreground">
            {{
              item.sent_at
                ? "Gesendet: " + new Date(item.sent_at).toLocaleString("de-DE")
                : item.last_error || "In Warteschlange"
            }}
          </p>
        </div>
      </div>
      <p v-else class="text-sm text-muted-foreground">
        Noch keine Zustellungen.
      </p>
    </Dialog>
  </div>
</template>

<script setup lang="ts">
import { ref, onMounted } from "vue";
import axios from "axios";
import {
  Plus,
  Info,
  AlertCircle,
  Pencil,
  Send,
  History,
  Loader2,
} from "lucide-vue-next";
import Button from "@/components/ui/Button.vue";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import Badge from "@/components/ui/Badge.vue";
import Dialog from "@/components/ui/Dialog.vue";
import DialogFooter from "@/components/ui/DialogFooter.vue";
import UiInput from "@/components/ui/Input.vue";
import UiLabel from "@/components/ui/Label.vue";
import Progress from "@/components/ui/Progress.vue";
import { notifySuccess } from "@/utils/notify";

interface Channel {
  id?: number;
  name: string;
  homeserver: string;
  room_id: string;
  token_key: string;
  enabled: boolean;
  severities: string[];
  send_resolved: boolean;
}

const base = "/alerts/channels/matrix/";

const channels = ref<Channel[]>([]);
const loading = ref(false);
const error = ref("");
const editing = ref(false);
const saving = ref(false);
const saveError = ref("");
const testing = ref<number | null>(null);
const form = ref<Channel>({
  name: "",
  homeserver: "",
  room_id: "",
  token_key: "",
  enabled: false,
  severities: [],
  send_resolved: false,
});
const showHistory = ref(false);
const deliveries = ref<
  Array<{ id: number; alert_id: number; event: string; sent_at?: string; last_error?: string }>
>([]);
const historyName = ref("");

const severityOptions = [
  { label: "Fehler", value: "error" },
  { label: "Warnung", value: "warning" },
  { label: "Information", value: "info" },
];

function toggleSeverity(value: string) {
  const current = form.value.severities ?? [];
  form.value.severities = current.includes(value)
    ? current.filter((v) => v !== value)
    : [...current, value];
}

function message(e: unknown): string {
  const err = e as { response?: { data?: { detail?: unknown } } };
  if (typeof err.response?.data?.detail === "string") return err.response.data.detail;
  return JSON.stringify(err.response?.data ?? "Anfrage fehlgeschlagen.");
}

async function load() {
  loading.value = true;
  error.value = "";
  try {
    channels.value = (await axios.get<Channel[]>(base)).data;
  } catch (e) {
    error.value = message(e);
  } finally {
    loading.value = false;
  }
}

function edit(channel?: Channel) {
  form.value = channel
    ? { ...channel, severities: [...channel.severities] }
    : {
        name: "",
        homeserver: "",
        room_id: "",
        token_key: "matrix_bot_token",
        enabled: false,
        severities: ["error", "warning"],
        send_resolved: true,
      };
  saveError.value = "";
  editing.value = true;
}

async function save() {
  saving.value = true;
  saveError.value = "";
  try {
    if (form.value.id) {
      await axios.put(`${base}${form.value.id}/`, form.value);
    } else {
      await axios.post(base, form.value);
    }
    editing.value = false;
    await load();
  } catch (e) {
    saveError.value = message(e);
  } finally {
    saving.value = false;
  }
}

async function test(channel: Channel) {
  if (!channel.id) return;
  testing.value = channel.id;
  error.value = "";
  try {
    await axios.post(`${base}${channel.id}/test/`);
    notifySuccess("Testnachricht gesendet.");
  } catch (e) {
    error.value = message(e);
  } finally {
    testing.value = null;
  }
}

async function history(channel: Channel) {
  if (!channel.id) return;
  error.value = "";
  try {
    deliveries.value = (await axios.get(`${base}${channel.id}/history/`)).data;
    historyName.value = channel.name;
    showHistory.value = true;
  } catch (e) {
    error.value = message(e);
  }
}

onMounted(load);
</script>