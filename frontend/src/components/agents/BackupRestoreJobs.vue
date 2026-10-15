<template>
  <section class="space-y-2 rounded-md border p-3" aria-label="Wiederherstellungen">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <strong>Wiederherstellungen dieser Sicherung</strong>
      <UiButton variant="ghost" size="sm" :disabled="loading || busy" @click="load">Aktualisieren</UiButton>
    </div>
    <p v-if="loading && !jobs.length" class="text-xs" role="status">Status wird geladen …</p>
    <p v-else-if="!jobs.length && !error" class="text-xs text-muted-foreground">
      Für diese Sicherungskopie wurde noch keine Wiederherstellung gestartet.
    </p>
    <ul v-else class="space-y-2" aria-live="polite">
      <li v-for="job in jobs" :key="job.id" class="border-l-4 pl-3 text-xs" :style="{ borderColor: colors[job.status] || '#eab308' }">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <strong>{{ labels[job.status] || "Unbekannter Status" }}</strong>
          <span class="text-muted-foreground">{{ new Date(job.updated_at || job.created_at).toLocaleString("de-DE") }}</span>
        </div>
        <p>{{ job.files || 0 }} Dateien · {{ megabytes(job.bytes_restored) }} MiB geschrieben</p>
        <p v-if="job.destination" class="break-all text-muted-foreground">Ziel: {{ job.destination }}</p>
        <p v-if="job.error" class="break-words text-destructive">{{ job.error }}</p>
        <UiButton v-if="isActive(job)" variant="ghost" size="sm" :disabled="busy" @click="cancel(job)">Wiederherstellung abbrechen</UiButton>
      </li>
    </ul>
    <p v-if="error" role="alert" class="text-xs text-destructive">{{ error }}</p>
  </section>
</template>

<script setup>
import { onBeforeUnmount, onMounted, ref } from "vue";
import { cancelBackupRestoreJob, fetchBackupRestoreJobs } from "@/api/qdtBackup";
import UiButton from "@/components/ui/Button.vue";

const props = defineProps({
  runId: { type: Number, required: true },
  source: { type: String, required: true },
});
const jobs = ref([]);
const loading = ref(false);
const busy = ref(false);
const error = ref("");
const labels = {
  queued: "Wartet auf den Agenten",
  running: "Läuft",
  success: "Abgeschlossen",
  failed: "Fehlgeschlagen",
  canceled: "Abgebrochen",
};
const colors = { queued: "#0ea5e9", running: "#0ea5e9", success: "#16a34a", failed: "#ef4444", canceled: "#eab308" };
let disposed = false;
let timer;

function isActive(job) {
  return job.status === "queued" || job.status === "running";
}

function megabytes(value) {
  return ((Number(value) || 0) / 1048576).toFixed(1);
}

function message(err) {
  const body = err.response?.data;
  return (typeof body === "string" ? body : body?.detail || body?.message) || err.message || "Status nicht erreichbar.";
}

async function load() {
  if (disposed || loading.value) return;
  loading.value = true;
  try {
    const rows = await fetchBackupRestoreJobs(props.runId, props.source);
    if (!disposed) {
      jobs.value = Array.isArray(rows) ? rows : [];
      error.value = "";
    }
  } catch (err) {
    if (!disposed) error.value = message(err);
  } finally {
    if (!disposed) loading.value = false;
  }
}

async function cancel(job) {
  if (busy.value || !isActive(job)) return;
  busy.value = true;
  try {
    await cancelBackupRestoreJob(job.id);
    error.value = "";
  } catch (err) {
    if (!disposed) error.value = message(err);
  } finally {
    if (!disposed) busy.value = false;
  }
  await load();
}

defineExpose({ load });
onMounted(() => {
  load();
  timer = window.setInterval(load, 5000);
});
onBeforeUnmount(() => {
  disposed = true;
  window.clearInterval(timer);
});
</script>
