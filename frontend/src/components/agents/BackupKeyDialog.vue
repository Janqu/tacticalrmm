<template>
  <Dialog :open="true" :title="`Notfallschlüssel · ${profile.name}`" @update:open="close">
    <div class="max-h-[75vh] space-y-3 overflow-y-auto pr-1 text-sm">
      <div class="border-l-4 pl-3" :style="{ borderColor: ready ? '#16a34a' : '#eab308' }">
        <strong>{{ ready ? "Schlüsseldatei hinterlegt" : "Keine Schlüsseldatei hinterlegt" }}</strong>
        <p class="text-xs text-muted-foreground">
          Der Schlüssel entschlüsselt diese Sicherung. Geht das Gerät verloren, ist die Sicherung ohne Schlüsseldatei
          <strong>und</strong> Kennwort nicht wiederherstellbar. Beides gehört außerhalb des RMM aufbewahrt.
        </p>
      </div>

      <form v-if="!ready" class="space-y-2 rounded-md border p-3" @submit.prevent="create">
        <strong>Schlüsseldatei einrichten</strong>
        <p class="text-xs text-muted-foreground">
          Das Gerät verschlüsselt seinen Backup-Schlüssel mit diesem Kennwort. Das Kennwort wird nicht gespeichert und
          lässt sich nicht zurücksetzen.
        </p>
        <label class="block space-y-1">
          <span class="text-xs">Kennwort (mindestens 12 Zeichen)</span>
          <Input v-model="password" type="password" autocomplete="new-password" :disabled="busy" maxlength="1024" />
        </label>
        <label class="block space-y-1">
          <span class="text-xs">Kennwort wiederholen</span>
          <Input v-model="confirm" type="password" autocomplete="new-password" :disabled="busy" maxlength="1024" />
        </label>
        <label v-if="recoveryAgents.length" class="block space-y-1">
          <span class="text-xs">Erstellen über</span>
          <select v-model="exportAgent" :disabled="busy" class="h-9 w-full rounded-md border border-input bg-background px-3">
            <option value="">Originalgerät</option>
            <option v-for="candidate in recoveryAgents" :key="candidate.agent_id" :value="candidate.agent_id">
              {{ candidate.hostname }} · {{ candidate.site }}
            </option>
          </select>
          <span class="block text-xs text-muted-foreground">
            Ein anderes Gerät kommt infrage, wenn es den Schlüssel bereits hat und das Originalgerät fehlt.
          </span>
        </label>
        <UiButton type="submit" size="sm" :disabled="busy || !!passwordProblem(password, confirm)">Einrichten</UiButton>
        <p v-if="passwordProblem(password, confirm) && (password || confirm)" class="text-xs text-destructive">
          {{ passwordProblem(password, confirm) }}
        </p>
      </form>

      <div v-if="ready" class="space-y-2 rounded-md border p-3">
        <strong>Schlüsseldatei sichern</strong>
        <UiButton variant="outline" size="sm" :disabled="busy" @click="download">Schlüsseldatei anzeigen</UiButton>
      </div>

      <form v-if="ready" class="space-y-2 rounded-md border p-3" @submit.prevent="changePassword">
        <strong>Kennwort ändern</strong>
        <p class="text-xs text-muted-foreground">
          Hüllt denselben Schlüssel in ein neues Kennwort. Bereits ausgelagerte Kopien bleiben mit dem alten Kennwort gültig.
        </p>
        <label class="block space-y-1">
          <span class="text-xs">Bisheriges Kennwort</span>
          <Input v-model="currentPassword" type="password" autocomplete="off" :disabled="busy" maxlength="1024" />
        </label>
        <label class="block space-y-1">
          <span class="text-xs">Neues Kennwort (mindestens 12 Zeichen)</span>
          <Input v-model="password" type="password" autocomplete="new-password" :disabled="busy" maxlength="1024" />
        </label>
        <label class="block space-y-1">
          <span class="text-xs">Neues Kennwort wiederholen</span>
          <Input v-model="confirm" type="password" autocomplete="new-password" :disabled="busy" maxlength="1024" />
        </label>
        <UiButton type="submit" size="sm" :disabled="busy || !currentPassword || !!passwordProblem(password, confirm)">
          Kennwort ändern
        </UiButton>
        <p v-if="passwordProblem(password, confirm) && (password || confirm)" class="text-xs text-destructive">
          {{ passwordProblem(password, confirm) }}
        </p>
      </form>

      <section v-if="keyPackage" class="space-y-2 rounded-md border border-primary/40 p-3">
        <strong>Diese Schlüsseldatei jetzt außerhalb des RMM sichern</strong>
        <p class="text-xs text-muted-foreground">
          Sie wird hier nur bis zum Schließen des Fensters angezeigt. Ohne sie und ihr Kennwort ist keine
          Wiederherstellung auf einem Ersatzgerät möglich.
        </p>
        <!-- Sealed envelope, shown as plain text only. -->
        <textarea :value="keyPackage" readonly rows="4" class="w-full rounded-md border border-input bg-background px-3 py-2 font-mono text-xs"></textarea>
        <div class="flex flex-wrap gap-2">
          <UiButton variant="outline" size="sm" @click="copyPackage">In die Zwischenablage</UiButton>
          <UiButton variant="outline" size="sm" @click="savePackage">Als Datei speichern</UiButton>
          <UiButton variant="ghost" size="sm" @click="keyPackage = ''">Ausblenden</UiButton>
        </div>
      </section>

      <p v-if="message" role="status" class="text-xs">{{ message }}</p>
      <p v-if="error" role="alert" class="text-destructive">{{ error }}</p>

      <div class="flex justify-end">
        <UiButton variant="ghost" :disabled="busy" @click="close">Schließen</UiButton>
      </div>
    </div>
  </Dialog>
</template>

<script setup>
import { onMounted, ref } from "vue";
import { copyToClipboard } from "quasar";
import { backupProfileKey, fetchBackupRecoveryAgents } from "@/api/qdtBackup";
import { notifySuccess } from "@/utils/notify";
import Dialog from "@/components/ui/Dialog.vue";
import Input from "@/components/ui/Input.vue";
import UiButton from "@/components/ui/Button.vue";

const props = defineProps({ profile: { type: Object, required: true } });
const emit = defineEmits(["close", "saved"]);
const ready = ref(Boolean(props.profile.recovery_ready));
const password = ref("");
const confirm = ref("");
const currentPassword = ref("");
const exportAgent = ref("");
const keyPackage = ref("");
const recoveryAgents = ref([]);
const busy = ref(false);
const error = ref("");
const message = ref("");

// Mirrors the API limits: 12 to 1024 bytes, and a typo in a password nobody can
// reset must not reach the device.
function passwordProblem(value, repeat) {
  const length = new TextEncoder().encode(value || "").length;
  if (length < 12) return "Kennwort benötigt mindestens 12 Zeichen.";
  if (length > 1024) return "Kennwort darf höchstens 1024 Bytes lang sein.";
  if (value !== repeat) return "Die Kennwörter stimmen nicht überein.";
  return "";
}

function keyRequest(state) {
  if (state.operation === "change_password") {
    return { operation: "change_password", password: state.currentPassword || "", new_password: state.password || "" };
  }
  if (state.exportAgent) {
    return { operation: "export", password: state.password || "", target_agent: state.exportAgent };
  }
  return { operation: "setup", password: state.password || "" };
}

function keyFileName(name) {
  const safe = String(name || "backup").replace(/[^A-Za-z0-9_-]+/g, "-").replace(/^-+|-+$/g, "") || "backup";
  return `qdt-notfallschluessel-${safe}.txt`;
}

function extract(err) {
  const body = err.response?.data;
  return (typeof body === "string" ? body : body?.detail || body?.message) || err.message || "Anfrage fehlgeschlagen.";
}

async function run(payload, done) {
  if (busy.value) return;
  busy.value = true;
  error.value = "";
  message.value = "";
  try {
    const result = await backupProfileKey(props.profile.id, payload);
    if (typeof result?.package === "string") keyPackage.value = result.package;
    message.value = done;
    password.value = "";
    confirm.value = "";
    currentPassword.value = "";
    ready.value = true;
    emit("saved");
  } catch (err) {
    error.value = extract(err);
  } finally {
    busy.value = false;
  }
}

async function create() {
  if (passwordProblem(password.value, confirm.value)) return;
  await run(keyRequest({ password: password.value, exportAgent: exportAgent.value }), "Schlüsseldatei eingerichtet.");
}

async function changePassword() {
  if (passwordProblem(password.value, confirm.value) || !currentPassword.value) return;
  await run(
    keyRequest({ operation: "change_password", currentPassword: currentPassword.value, password: password.value }),
    "Kennwort geändert.",
  );
}

async function download() {
  await run({ operation: "download" }, "Schlüsseldatei geladen.");
}

function copyPackage() {
  copyToClipboard(keyPackage.value).then(() => notifySuccess("Schlüsseldatei kopiert"));
}

function savePackage() {
  const url = URL.createObjectURL(new Blob([keyPackage.value], { type: "text/plain" }));
  const link = document.createElement("a");
  link.href = url;
  link.download = keyFileName(props.profile.name);
  link.click();
  URL.revokeObjectURL(url);
}

function close() {
  if (busy.value) return;
  keyPackage.value = "";
  emit("close");
}

onMounted(async () => {
  if (ready.value) return;
  try {
    const rows = await fetchBackupRecoveryAgents(props.profile.id);
    recoveryAgents.value = (Array.isArray(rows) ? rows : []).filter((row) => row.agent_id && row.agent_id !== props.profile.agent);
  } catch {
    recoveryAgents.value = [];
  }
});
</script>
