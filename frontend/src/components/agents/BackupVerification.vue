<template>
  <section class="space-y-2 rounded-md border p-3" aria-label="Integritätsprüfung">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <strong>Integrität der {{ source === 'replica' ? 'Zweitkopie' : 'primären Sicherung' }}</strong>
      <UiButton variant="outline" size="sm" :disabled="busy || loading || !!error || active" @click="start">Vollständig prüfen</UiButton>
    </div>
    <p class="text-xs text-muted-foreground">Liest und entschlüsselt alle gesicherten Daten. Schreibt keine Dateien zurück; ersetzt keinen Datenbank- oder Systemstarttest.</p>
    <p v-if="loading && !latest" class="text-xs" role="status">Prüfstatus wird geladen …</p>
    <p v-else-if="!latest && !error" class="text-xs text-muted-foreground">Diese Sicherungskopie wurde noch nicht vollständig geprüft.</p>
    <div v-if="latest" class="border-l-4 pl-3 text-xs" :style="{ borderColor: colors[latest.status] || '#eab308' }" aria-live="polite">
      <strong>{{ labels[latest.status] || 'Unbekannter Prüfstatus' }}</strong>
      <span> · {{ new Date(latest.updated_at || latest.created_at).toLocaleString('de-DE') }}</span>
      <p>{{ latest.files || 0 }} Dateien · {{ ((latest.bytes_restored || 0) / 1048576).toFixed(1) }} MiB gelesen</p>
      <p v-if="latest.error" class="break-words text-destructive">{{ latest.error }}</p>
      <UiButton v-if="active" variant="ghost" size="sm" :disabled="busy" @click="cancel">Prüfung abbrechen</UiButton>
    </div>
    <p v-if="error" role="alert" class="text-xs text-destructive">{{ error }}</p>
    <UiButton v-if="error" variant="ghost" size="sm" :disabled="busy" @click="load">Status erneut laden</UiButton>
  </section>
</template>

<script setup>
import { computed, onMounted, onBeforeUnmount, ref } from "vue";
import { verifyBackupRun, fetchBackupVerifications, cancelBackupVerification } from "@/api/qdtBackup";
import UiButton from "@/components/ui/Button.vue";
const props = defineProps({ runId: { type: Number, required: true }, source: { type: String, required: true } });
const latest = ref(null), busy = ref(false), loading = ref(false), error = ref("");
const active = computed(() => ["queued", "running"].includes(latest.value?.status));
const labels = { queued: "Prüfung wartet", running: "Prüfung läuft", success: "Vollständig gelesen und geprüft", failed: "Prüfung fehlgeschlagen", canceled: "Prüfung abgebrochen" };
const colors = { queued: "#0ea5e9", running: "#0ea5e9", success: "#16a34a", failed: "#ef4444", canceled: "#eab308" };
let disposed = false, timer;
const message = (err) => err.response?.data?.message || err.response?.data?.detail || (typeof err.response?.data === "string" ? err.response.data : err.message) || "Prüfstatus nicht erreichbar.";
async function load() {
  if (disposed || loading.value || busy.value) return;
  loading.value = true;
  try {
    const rows = await fetchBackupVerifications(props.runId, props.source);
    if (!disposed) { latest.value = rows?.[0] || null; error.value = ""; }
  } catch (err) { if (!disposed) error.value = message(err); }
  finally { if (!disposed) loading.value = false; }
}
async function start() {
  if (busy.value || active.value || loading.value || error.value) return;
  busy.value = true;
  try {
    const result = await verifyBackupRun(props.runId, props.source);
    if (!disposed) latest.value = { ...result, created_at: new Date().toISOString() };
  } catch (err) { if (!disposed) error.value = message(err); }
  finally { if (!disposed) busy.value = false; }
}
async function cancel() {
  if (busy.value || !active.value) return;
  busy.value = true;
  try { await cancelBackupVerification(latest.value.id); }
  catch (err) { if (!disposed) error.value = message(err); }
  finally { if (!disposed) busy.value = false; }
  if (!error.value) await load();
}
onMounted(() => { load(); timer = window.setInterval(load, 5000); });
onBeforeUnmount(() => { disposed = true; window.clearInterval(timer); });
</script>
