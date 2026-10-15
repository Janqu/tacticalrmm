<template>
  <Dialog :open="true" title="Sicherung durchsuchen" :description="`${run.profile_name} · Sicherung #${run.id}`" @update:open="close">
    <div class="max-h-[75vh] space-y-3 overflow-y-auto pr-1 text-sm">
      <p class="text-muted-foreground">Gesicherte Dateien ansehen und auswählen. Der Quell-Agent muss mit seinem Backup-Schlüssel erreichbar sein.</p>
      <label class="block space-y-1">
        <span>Sicherungskopie</span>
        <Select v-model="source" :options="sourceOptions" :disabled="restoring" @update:model-value="changeSource" />
      </label>
      <label v-if="run.profile" class="block space-y-1">
        <span>Wiederherstellen auf</span>
        <Select v-model="target" :options="targetOptions" :disabled="restoring" @update:model-value="changeTarget" />
        <span class="block text-xs text-muted-foreground">
          Suche, Vorschau und Wiederherstellung laufen über dieses Gerät. Es braucht den Backup-Schlüssel des Profils.
        </span>
      </label>

      <section v-if="target" class="space-y-2 rounded-md border p-3" aria-label="Backup-Schlüssel auf dem Zielgerät">
        <strong>Schlüssel auf dem Zielgerät</strong>
        <p class="text-xs text-muted-foreground">
          Ohne den Schlüssel kann das Zielgerät die Sicherung nicht entschlüsseln. Solange das Quellgerät erreichbar ist,
          wird der Schlüssel direkt kopiert. Ist es verloren, wird die Notfall-Schlüsseldatei mit ihrem Kennwort importiert.
        </p>
        <div class="flex flex-wrap gap-2">
          <UiButton variant="outline" size="sm" :disabled="keyBusy || restoring" @click="copyKey">Vom Quellgerät kopieren</UiButton>
          <UiButton variant="ghost" size="sm" :disabled="keyBusy || restoring" @click="showImport = !showImport">
            {{ showImport ? "Import schließen" : "Notfalldatei importieren" }}
          </UiButton>
        </div>
        <form v-if="showImport" class="space-y-2" @submit.prevent="importKey">
          <label class="block space-y-1">
            <span class="text-xs">Kennwort der Schlüsseldatei (mindestens 12 Zeichen)</span>
            <Input v-model="keyPassword" type="password" autocomplete="off" :disabled="keyBusy" maxlength="1024" />
          </label>
          <label class="block space-y-1">
            <span class="text-xs">Schlüsseldatei (leer lassen, wenn im Profil hinterlegt)</span>
            <Textarea v-model="keyPackage" :disabled="keyBusy" maxlength="4096" rows="3" class="font-mono text-xs" />
          </label>
          <UiButton type="submit" size="sm" :disabled="keyBusy || keyPassword.length < 12">Importieren</UiButton>
        </form>
        <p v-if="keyMessage" role="status" class="text-xs">{{ keyMessage }}</p>
        <p v-if="keyError" role="alert" class="text-xs text-destructive">{{ keyError }}</p>
      </section>

      <BackupVerification :key="source" :run-id="run.id" :source="source" />
      <BackupRestoreJobs ref="restoreJobs" :key="`jobs-${source}`" :run-id="run.id" :source="source" />
      <form class="flex gap-2" @submit.prevent="search">
        <Input v-model="query" aria-label="Dateiname oder Pfad suchen" placeholder="Dateiname oder Pfad suchen" maxlength="1000" :disabled="restoring" />
        <UiButton variant="outline" type="submit" :disabled="restoring">Suchen</UiButton>
      </form>
      <p v-if="error" role="alert" class="text-destructive">{{ error }}</p>
      <div :aria-busy="loading" class="rounded-md border">
        <p v-if="loading" role="status" class="p-4 text-muted-foreground">Gesicherte Dateien werden geladen …</p>
        <p v-else-if="!files.length && !error" class="p-4 text-muted-foreground">Keine Dateien gefunden.</p>
        <ul v-else class="max-h-56 divide-y overflow-auto">
          <li v-for="file in files" :key="file.path" class="flex items-start gap-2 p-2">
            <Checkbox
              class="mt-1"
              :aria-label="`${file.path} auswählen`"
              :model-value="selected.includes(file.path)"
              :disabled="restoring || (selected.length >= 1000 && !selected.includes(file.path))"
              @update:model-value="(checked) => toggleFile(file.path, checked)"
            />
            <div class="min-w-0 flex-1">
              <button type="button" class="break-all text-left text-primary underline-offset-2 hover:underline" :disabled="restoring" @click="previewFile(file)">{{ file.path }}</button>
              <p class="text-xs text-muted-foreground">{{ bytes(file.size) }} · {{ file.modified }}</p>
            </div>
          </li>
        </ul>
      </div>
      <div class="flex items-center justify-between gap-2">
        <UiButton variant="outline" size="sm" :disabled="loading || restoring || !pages.length" @click="previousPage">Zurück</UiButton>
        <span class="text-xs text-muted-foreground">{{ total ? offset + 1 : 0 }}–{{ offset + files.length }} von {{ total }}</span>
        <UiButton variant="outline" size="sm" :disabled="loading || restoring || !files.length || offset + files.length >= total" @click="nextPage">Weiter</UiButton>
      </div>
      <section v-if="previewPath" class="space-y-2 rounded-md border p-3">
        <div class="flex items-start justify-between gap-2">
          <h4 class="break-all font-medium">{{ previewPath }}</h4>
          <UiButton variant="ghost" size="sm" @click="clearPreview">Schließen</UiButton>
        </div>
        <p v-if="previewLoading" role="status">Vorschau wird geladen …</p>
        <p v-else-if="previewError" role="alert" class="text-destructive">{{ previewError }}</p>
        <!-- Backup contents are untrusted; render them strictly as text. -->
        <pre v-else class="max-h-48 overflow-auto whitespace-pre-wrap break-all text-xs">{{ previewText }}</pre>
        <p v-if="previewTruncated" class="text-xs text-muted-foreground">Vorschau auf die ersten 512 KiB begrenzt. Die Wiederherstellung umfasst die vollständige Datei.</p>
      </section>
      <div class="flex items-center justify-between gap-2">
        <p>{{ selected.length }} Dateien ausgewählt (max. 1000)</p>
        <UiButton variant="ghost" size="sm" :disabled="restoring || !selected.length" @click="selected = []">Auswahl leeren</UiButton>
      </div>
      <label class="block space-y-1">
        <span>Zielordner auf {{ target ? "dem Zielgerät" : "dem Quellgerät" }} (optional)</span>
        <Input v-model="destination" :disabled="restoring" placeholder="Standard-Restore-Ordner" maxlength="1000" />
      </label>
      <p class="text-xs text-muted-foreground">Ein eigenes Ziel muss als absoluter Pfad bereits existieren. Die Dateien werden in einem neuen Unterordner wiederhergestellt; vorhandene Dateien bleiben erhalten.</p>
      <div class="flex flex-wrap justify-end gap-2">
        <UiButton variant="ghost" :disabled="restoring" @click="close">Schließen</UiButton>
        <UiButton variant="outline" :disabled="restoring || loading || !!error" @click="restoreSelected(true)">Gesamte Sicherung</UiButton>
        <UiButton :disabled="restoring || loading || !selected.length" @click="restoreSelected()">{{ restoring ? "Wird gestartet …" : "Auswahl wiederherstellen" }}</UiButton>
      </div>
    </div>
  </Dialog>
</template>

<script setup>
import { computed, onMounted, onBeforeUnmount, ref } from "vue";
import { backupProfileKey, fetchBackupRecoveryAgents, inspectBackupRun, restoreBackupRun } from "@/api/qdtBackup";
import { notifySuccess } from "@/utils/notify";
import Dialog from "@/components/ui/Dialog.vue";
import Input from "@/components/ui/Input.vue";
import UiButton from "@/components/ui/Button.vue";
import Checkbox from "@/components/ui/Checkbox.vue";
import Select from "@/components/ui/Select.vue";
import Textarea from "@/components/ui/Textarea.vue";
import BackupVerification from "@/components/agents/BackupVerification.vue";
import BackupRestoreJobs from "@/components/agents/BackupRestoreJobs.vue";

const props = defineProps({ run: { type: Object, required: true } });
const emit = defineEmits(["close"]);
const source = ref("primary");
const target = ref("");
const sourceOptions = [
  { label: "Primäre Sicherung", value: "primary" },
  { label: "Zweitkopie", value: "replica" },
];
const recoveryAgents = ref([]);
const restoreJobs = ref(null);
const keyBusy = ref(false);
const keyError = ref("");
const keyMessage = ref("");
const keyPassword = ref("");
const keyPackage = ref("");
const showImport = ref(false);
const query = ref("");
const files = ref([]);
const total = ref(0);
const offset = ref(0);
const pages = ref([]);
const selected = ref([]);
const destination = ref("");
const loading = ref(false);
const restoring = ref(false);
const error = ref("");
const previewPath = ref("");
const previewText = ref("");
const previewError = ref("");
const previewLoading = ref(false);
const previewTruncated = ref(false);
let listRequest;
let previewRequest;
let activeQuery = "";

function message(err) {
  const body = err.response?.data;
  return (typeof body === "string" ? body : body?.detail || body?.message) || err.message || "Anfrage fehlgeschlagen.";
}

async function loadFiles(nextOffset = 0) {
  listRequest?.abort();
  const request = new AbortController();
  listRequest = request;
  loading.value = true;
  error.value = "";
  files.value = [];
  offset.value = nextOffset;
  try {
    const result = await inspectBackupRun(props.run.id, { operation: "list", source: source.value, target_agent: target.value, query: activeQuery, offset: nextOffset }, request.signal);
    if (request.signal.aborted) return;
    files.value = result.files || [];
    total.value = result.total;
  } catch (err) {
    if (!request.signal.aborted) { error.value = message(err); total.value = 0; }
  } finally {
    if (!request.signal.aborted) loading.value = false;
  }
}

function search() {
  if (restoring.value) return;
  activeQuery = query.value.trim();
  pages.value = [];
  loadFiles();
}

function changeSource() {
  selected.value = [];
  clearPreview();
  search();
}

const targetOptions = computed(() => [
  { label: `Quellgerät${props.run.agent_hostname ? ` (${props.run.agent_hostname})` : ""}`, value: "" },
  ...recoveryAgents.value.map((candidate) => ({
    label: `${candidate.hostname} · ${candidate.site}`,
    value: candidate.agent_id,
  })),
]);

// The checkbox primitive carries a single value; the selection stays an array.
function toggleFile(path, checked) {
  const next = new Set(selected.value);
  if (checked) next.add(path);
  else next.delete(path);
  selected.value = Array.from(next);
}

function changeTarget() {
  keyError.value = "";
  keyMessage.value = "";
  changeSource();
}

// Kept pure so the target, selection and destination rules stay testable.
function restoreRequest(state) {
  return {
    source: state.source || "primary",
    target_agent: state.target || "",
    paths: state.all ? [] : [...(state.paths || [])],
    destination: String(state.destination || "").trim(),
  };
}

async function loadRecoveryAgents() {
  if (!props.run.profile) return;
  try {
    const rows = await fetchBackupRecoveryAgents(props.run.profile);
    recoveryAgents.value = (Array.isArray(rows) ? rows : []).filter((row) => row.agent_id && row.agent_id !== props.run.agent);
  } catch {
    // A role without site management keeps the source device as the only target.
    recoveryAgents.value = [];
  }
}

async function runKeyOperation(payload, done) {
  if (keyBusy.value || !props.run.profile) return;
  keyBusy.value = true;
  keyError.value = "";
  keyMessage.value = "";
  try {
    await backupProfileKey(props.run.profile, payload);
    keyMessage.value = done;
  } catch (err) {
    keyError.value = message(err);
  } finally {
    keyBusy.value = false;
  }
}

async function copyKey() {
  await runKeyOperation(
    { operation: "copy", target_agent: target.value },
    "Schlüssel auf das Zielgerät kopiert.",
  );
}

async function importKey() {
  if (keyPassword.value.length < 12) return;
  await runKeyOperation(
    { operation: "import", target_agent: target.value, password: keyPassword.value, package: keyPackage.value.trim() },
    "Schlüsseldatei auf dem Zielgerät importiert.",
  );
  if (!keyError.value) {
    keyPassword.value = "";
    keyPackage.value = "";
    showImport.value = false;
  }
}

function nextPage() {
  pages.value.push(offset.value);
  loadFiles(offset.value + files.value.length);
}

function previousPage() { loadFiles(pages.value.pop() ?? 0); }

function clearPreview() {
  previewRequest?.abort();
  previewPath.value = "";
  previewText.value = "";
  previewError.value = "";
  previewTruncated.value = false;
}

async function previewFile(file) {
  clearPreview();
  const request = new AbortController();
  previewRequest = request;
  previewPath.value = file.path;
  previewLoading.value = true;
  try {
    const result = await inspectBackupRun(props.run.id, { operation: "content", source: source.value, target_agent: target.value, path: file.path, offset: 0 }, request.signal);
    if (request.signal.aborted) return;
    if (result.size === 0) previewText.value = "(Leere Datei)";
    else if (/^(text\/|application\/(json|xml)\b)/i.test(result.mime || "")) {
      previewText.value = new TextDecoder().decode(Uint8Array.from(atob(result.data), char => char.charCodeAt(0)));
      previewTruncated.value = !result.eof;
    } else previewText.value = `Für diesen Dateityp (${result.mime || "binär"}) ist keine Textvorschau verfügbar. Die Datei kann trotzdem wiederhergestellt werden.`;
  } catch (err) {
    if (!request.signal.aborted) previewError.value = message(err);
  } finally {
    if (!request.signal.aborted) previewLoading.value = false;
  }
}

async function restoreSelected(all = false) {
  if (restoring.value || (!all && (!selected.value.length || selected.value.length > 1000))) return;
  const label = all ? "Die gesamte Sicherung (unabhängig von Suche und Auswahl)" : `${selected.value.length} ausgewählte Dateien`;
  const device = target.value ? recoveryAgents.value.find((row) => row.agent_id === target.value)?.hostname || "dem Zielgerät" : "dem Quellgerät";
  if (!window.confirm(`${label} auf ${device} in einen neuen Restore-Unterordner wiederherstellen?`)) return;
  restoring.value = true;
  error.value = "";
  try {
    await restoreBackupRun(props.run.id, restoreRequest({ source: source.value, target: target.value, paths: selected.value, destination: destination.value, all }));
    notifySuccess("Wiederherstellung gestartet.");
    await restoreJobs.value?.load();
  } catch (err) { error.value = message(err); }
  finally { restoring.value = false; }
}

function close() { if (!restoring.value) emit("close"); }
function bytes(value) {
  if (value < 1024) return `${value} B`;
  if (value < 1024 * 1024) return `${(value / 1024).toFixed(1)} KiB`;
  return `${(value / 1024 / 1024).toFixed(1)} MiB`;
}

onMounted(() => {
  loadRecoveryAgents();
  loadFiles();
});
onBeforeUnmount(() => { listRequest?.abort(); previewRequest?.abort(); });
</script>
