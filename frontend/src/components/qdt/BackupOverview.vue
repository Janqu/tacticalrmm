<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <div class="q-dialog-plugin backup-dashboard border bg-background text-foreground">
      <header class="dashboard-header">
        <div>
          <div class="eyebrow text-muted-foreground">QDT · BACKUP MONITORING</div>
          <h2>Alle Sicherungen. Ein Blick.</h2>
          <p class="text-muted-foreground">14 Tage · alle berechtigten Kunden und Geräte · Tagesgrenzen in UTC</p>
        </div>
        <div class="flex items-center gap-2">
          <UiButton variant="outline" class="min-h-11" :disabled="loading" @click="load"><RefreshCw class="h-4 w-4" />Aktualisieren</UiButton>
          <UiButton variant="ghost" size="icon" class="min-h-11 min-w-11" aria-label="Übersicht schließen" @click="onDialogCancel"><X class="h-5 w-5" /></UiButton>
        </div>
      </header>
      <div class="dashboard-body" :aria-busy="loading">
        <p v-if="error" role="alert" class="rounded-lg border border-destructive/40 p-3 text-destructive">{{ error }}</p>
        <p v-if="loading && !data" class="py-10 text-center text-muted-foreground" role="status">Backup-Verlauf wird geladen…</p>
        <template v-if="data">
          <div v-if="overdueCount || missingKeys || invalidSchedules || failedChecks" role="status" class="flex flex-wrap gap-3 rounded-lg border border-amber-500/40 p-3 text-sm">
            <button v-if="failedChecks" type="button" class="min-h-11 font-semibold text-destructive" :aria-pressed="filter === 'verification_failed'" @click="filter = filter === 'verification_failed' ? '' : 'verification_failed'">{{ failedChecks }} Integritätsprüfungen fehlgeschlagen</button>
            <button v-if="overdueCount" type="button" class="min-h-11 font-semibold text-destructive" :aria-pressed="filter === 'overdue'" @click="filter = filter === 'overdue' ? '' : 'overdue'">{{ overdueCount }} Zeitpläne überfällig</button>
            <span v-if="missingKeys">{{ missingKeys }} Profile ohne hinterlegtes Recovery-Paket</span>
            <span v-if="invalidSchedules" class="text-destructive">{{ invalidSchedules }} ungültige Zeitpläne</span>
          </div>
          <div class="summary-grid">
            <button v-for="state in mainStates" :key="state" type="button" class="summary-card border bg-background text-left" :class="{ selected: filter === state }" :aria-pressed="filter === state" @click="filter = filter === state ? '' : state">
              <span class="flex items-center gap-2 text-sm"><span class="state-dot" :style="{ background: backupStates[state].color }" />{{ backupStates[state].label }}</span>
              <strong class="tabular-nums">{{ totals[state] }}</strong>
              <span class="text-xs text-muted-foreground">Läufe in 14 Tagen</span>
            </button>
          </div>
          <div class="distribution" aria-hidden="true">
            <span v-for="state in mainStates" :key="state" :style="{ background: backupStates[state].color, flexGrow: totals[state] }" />
          </div>
          <div class="toolbar">
            <Input v-model="search" class="max-w-lg" aria-label="Kunde, Gerät oder Backup suchen" placeholder="Kunde, Gerät oder Backup suchen…" />
            <UiButton v-if="filter" variant="ghost" @click="filter = ''">Filter zurücksetzen</UiButton>
            <span class="text-xs text-muted-foreground tabular-nums">{{ rows.length }} {{ rows.length === 1 ? 'Profil' : 'Profile' }} · Stand {{ formatTime(data.updated_at) }} UTC</span>
          </div>
          <div class="timeline-wrap rounded-xl border">
            <table class="timeline">
              <thead><tr><th class="profile-heading">Backup / Gerät</th><th v-for="day in data.days" :key="day" class="day-heading">{{ shortDay(day) }}</th><th class="last-heading">Letzter Lauf</th></tr></thead>
              <tbody>
                <tr v-for="profile in rows" :key="profile.id">
                  <td class="profile-cell">
                    <button type="button" class="profile-link" @click="openDetails(profile)">{{ profile.name }}</button>
                    <div class="text-xs text-muted-foreground">{{ profile.client }} · {{ profile.site }}</div>
                    <div class="mt-1 text-xs font-medium">{{ profile.agent }} <span v-if="!profile.enabled" class="text-muted-foreground">· deaktiviert</span></div>
                    <div v-if="profile.overdue_at" class="mt-1 text-xs font-semibold text-destructive">Geplanter Lauf fehlt seit {{ formatDate(profile.overdue_at) }} UTC</div>
                    <div v-if="profile.schedule_error" class="mt-1 text-xs text-destructive">{{ profile.schedule_error }}</div>
                  </td>
                  <td v-for="day in data.days" :key="day" class="day-cell">
                    <button type="button" class="day-button" :aria-label="`${profile.name}, ${day}: ${backupDayLabel(profile.byDay[day])}`" :title="backupDayLabel(profile.byDay[day])" @click="openDetails(profile, day)">
                      <span class="day-bar" :class="{ empty: !profile.byDay[day] }" :style="{ background: backupStates[backupDayState(profile.byDay[day])].color }" />
                    </button>
                  </td>
                  <td class="last-cell">
                    <span class="flex items-center gap-2 text-xs font-medium"><span class="state-dot" :style="{ background: backupStates[profile.latest?.health || 'empty'].color }" />{{ backupStates[profile.latest?.health || 'empty'].label }}</span>
                    <div class="mt-1 text-xs text-muted-foreground">{{ profile.latest ? formatDate(profile.latest.created_at) : 'Noch keine Sicherung' }}</div>
                    <div v-if="profile.latest" class="mt-2 text-xs" :class="profile.latest.verification_status === 'failed' ? 'font-semibold text-destructive' : 'text-muted-foreground'">
                      Primärkopie: {{ verificationLabels[profile.latest.verification_status] || 'Integrität ungeprüft' }}
                      <span v-if="profile.latest.verification_at"> · {{ formatDate(profile.latest.verification_at) }} UTC</span>
                    </div>
                  </td>
                </tr>
                <tr v-if="!rows.length"><td :colspan="data.days.length + 2" class="empty-table">{{ data.profiles.length ? 'Keine Profile passen zum Filter.' : 'Noch keine Backup-Profile eingerichtet.' }}</td></tr>
              </tbody>
            </table>
          </div>
          <div class="legend text-xs text-muted-foreground">
            <span v-for="(state, key) in backupStates" :key="key"><i class="legend-bar" :style="{ background: state.color }" />{{ state.label }}</span>
            <span>Pro Tag zählt der kritischste Status. Grau bedeutet keinen aufgezeichneten Lauf.</span>
          </div>
          <section v-if="selection" ref="detailsElement" class="details rounded-xl border p-4" aria-live="polite">
            <div class="flex flex-wrap items-start justify-between gap-2">
              <div><h3>{{ selection.name }}</h3><p class="text-xs text-muted-foreground">{{ selection.client }} · {{ selection.agent }} · {{ selectedDay || 'Letzte Läufe' }}{{ selectedDay ? ' (UTC)' : '' }}</p></div>
              <UiButton variant="ghost" size="sm" @click="closeDetails">Details schließen</UiButton>
            </div>
            <p v-if="detailLoading" class="py-4 text-sm text-muted-foreground">Läufe werden geladen…</p>
            <p v-else-if="detailError" role="alert" class="py-4 text-sm text-destructive">{{ detailError }}</p>
            <template v-else>
              <p v-if="!detailRuns.length" class="py-4 text-sm text-muted-foreground">Kein Lauf aufgezeichnet. Zeitplan: {{ selection.schedule || 'Manuell' }}.</p>
              <div v-for="run in detailRuns" :key="run.id" class="run-detail">
                <span class="run-stripe" :style="{ background: backupStates[backupRunHealth(run)].color }" />
                <div class="min-w-0 flex-1"><div class="text-sm font-medium">{{ backupStates[backupRunHealth(run)].label }} · {{ formatDate(run.created_at) }} UTC</div><p class="break-words text-xs text-muted-foreground">{{ run.error || run.replica_error || run.log_tail || `${run.files || 0} Dateien gesichert` }}</p></div>
                <UiButton v-if="run.status === 'success'" variant="outline" size="sm" @click="restoreRun = run">Dateien / Restore</UiButton>
              </div>
              <p v-if="detailRuns.length === 500" class="mt-3 text-xs text-muted-foreground">Anzeige auf die neuesten 500 Läufe begrenzt; die Tagesbalken berücksichtigen alle Läufe.</p>
            </template>
          </section>
          <footer class="text-xs text-muted-foreground">Automatische Aktualisierung alle 30 Sekunden. Überfällig: seit mindestens 15 Minuten kein geplanter Lauf gestartet. Grün bestätigt den Sicherungslauf; eine vollständige Leseprüfung lässt sich unter „Dateien / Restore“ starten. Ein hinterlegtes Recovery-Paket ersetzt keine separat aufbewahrte Schlüsselkopie.</footer>
        </template>
      </div>
      <BackupRestoreDialog v-if="restoreRun" :key="restoreRun.id" :run="restoreRun" @close="restoreRun = null" />
    </div>
  </q-dialog>
</template>

<script setup>
import { computed, nextTick, onMounted, onUnmounted, ref } from "vue";
import { useDialogPluginComponent } from "quasar";
import { RefreshCw, X } from "lucide-vue-next";
import { fetchBackupOverview, fetchBackupRuns } from "@/api/qdtBackup";
import { backupDayLabel, backupDayState, backupRunHealth, backupStates } from "@/utils/backupOverview";
import UiButton from "@/components/ui/Button.vue";
import Input from "@/components/ui/Input.vue";
import BackupRestoreDialog from "@/components/agents/BackupRestoreDialog.vue";

defineEmits([...useDialogPluginComponent.emits]);
const { dialogRef, onDialogHide, onDialogCancel } = useDialogPluginComponent();
const data = ref(null), loading = ref(false), error = ref("");
const search = ref(""), filter = ref("");
const selection = ref(null), selectedDay = ref(""), detailRuns = ref([]), detailLoading = ref(false), detailError = ref("");
const restoreRun = ref(null);
const detailsElement = ref(null);
const mainStates = ["success", "warning", "failed", "active"];
const overdueCount = computed(() => (data.value?.profiles || []).filter((p) => p.overdue_at).length);
const missingKeys = computed(() => (data.value?.profiles || []).filter((p) => !p.recovery_ready).length);
const invalidSchedules = computed(() => (data.value?.profiles || []).filter((p) => p.schedule_error).length);
const failedChecks = computed(() => (data.value?.profiles || []).filter((p) => p.latest?.verification_status === "failed").length);
const verificationLabels = { success: "vollständig gelesen", failed: "Prüfung fehlgeschlagen", running: "Prüfung läuft", queued: "Prüfung wartet", canceled: "Prüfung abgebrochen" };
let disposed = false, timer, detailRequest = 0;
const totals = computed(() => {
  const result = { success: 0, warning: 0, failed: 0, active: 0 };
  for (const profile of data.value?.profiles || []) for (const day of profile.days) for (const state of mainStates) result[state] += day[state];
  return result;
});
const rows = computed(() => (data.value?.profiles || []).filter((profile) => {
  const haystack = `${profile.name} ${profile.client} ${profile.site} ${profile.agent}`.toLocaleLowerCase();
  const matches = !filter.value || (filter.value === "overdue" ? !!profile.overdue_at : filter.value === "verification_failed" ? profile.latest?.verification_status === "failed" : profile.days.some((day) => day[filter.value] > 0));
  return haystack.includes(search.value.trim().toLocaleLowerCase()) && matches;
}).map((profile) => ({ ...profile, byDay: Object.fromEntries(profile.days.map((day) => [day.day, day])) })));
const shortDay = (day) => `${day.slice(8)}.${day.slice(5, 7)}`;
const formatDate = (value) => new Date(value).toLocaleString("de-DE", { timeZone: "UTC", day: "2-digit", month: "2-digit", hour: "2-digit", minute: "2-digit" });
const formatTime = (value) => new Date(value).toLocaleTimeString("de-DE", { timeZone: "UTC", hour: "2-digit", minute: "2-digit", second: "2-digit" });
async function load() {
  if (loading.value || disposed) return;
  loading.value = true;
  try {
    const result = await fetchBackupOverview();
    if (disposed) return;
    data.value = result;
    error.value = "";
    if (selection.value) await openDetails(selection.value, selectedDay.value, false);
  } catch { if (!disposed) error.value = data.value ? "Aktualisierung fehlgeschlagen. Angezeigte Daten entsprechen dem letzten erfolgreichen Abruf." : "Backup-Übersicht konnte nicht geladen werden. Bitte erneut aktualisieren."; }
  finally { if (!disposed) loading.value = false; }
}
async function openDetails(profile, day = "", reveal = true) {
  const request = ++detailRequest;
  selection.value = profile; selectedDay.value = day; detailRuns.value = []; detailError.value = ""; detailLoading.value = true;
  try {
    const runs = await fetchBackupRuns({ profile: profile.id, limit: 500, ...(day ? { day } : {}) });
    if (!disposed && request === detailRequest) detailRuns.value = runs || [];
  } catch { if (!disposed && request === detailRequest) detailError.value = "Läufe konnten nicht geladen werden. Bitte den Tagesbalken erneut auswählen."; }
  finally {
    if (!disposed && request === detailRequest) {
      detailLoading.value = false;
      if (reveal) {
        await nextTick();
        if (!disposed && request === detailRequest) detailsElement.value?.scrollIntoView({ block: "nearest" });
      }
    }
  }
}
function closeDetails() { detailRequest++; selection.value = null; detailLoading.value = false; }
onMounted(() => { load(); timer = window.setInterval(load, 30000); });
onUnmounted(() => { disposed = true; detailRequest++; window.clearInterval(timer); });
</script>

<style scoped>
.backup-dashboard { width: min(1440px, 96vw); max-width: 96vw !important; height: 90vh; border-radius: 20px; display: flex; flex-direction: column; box-shadow: 0 20px 60px #0003; }
.dashboard-header { padding: 26px 28px 20px; display: flex; justify-content: space-between; gap: 16px; border-bottom: 1px solid #94a3b833; }
.eyebrow { font-size: 10px; letter-spacing: .16em; font-weight: 700; margin-bottom: 8px; }
.backup-dashboard h2 { font-size: 27px; font-weight: 650; letter-spacing: -.03em; line-height: 1.2; margin: 0 0 8px; text-wrap: balance; }
.backup-dashboard h3 { font-size: 16px; line-height: 1.4; font-weight: 600; margin: 0; }
.backup-dashboard p { margin: 0; line-height: 1.6; }
.dashboard-header p { font-size: 12px; }
.dashboard-body { overflow: auto; padding: 22px 28px; display: flex; flex-direction: column; gap: 20px; }
.summary-grid { display: grid; grid-template-columns: repeat(4, 1fr); gap: 12px; }
.summary-card { border-radius: 12px; padding: 18px; display: flex; flex-direction: column; gap: 8px; transition: box-shadow 150ms, border-color 150ms; }
.summary-card strong { font-size: 32px; line-height: 1; font-weight: 650; letter-spacing: -.04em; }
.summary-card.selected { box-shadow: inset 0 0 0 2px #64748b; }
.state-dot { display: inline-block; width: 8px; height: 8px; border-radius: 50%; flex-shrink: 0; }
.distribution { display: flex; flex-shrink: 0; height: 5px; border-radius: 3px; overflow: hidden; background: #94a3b833; gap: 2px; }
.distribution span { flex-basis: 0; }
.toolbar { display: flex; align-items: center; flex-wrap: wrap; gap: 12px; }
.toolbar > span { margin-left: auto; }
.timeline-wrap { overflow: auto; flex-shrink: 0; }
.timeline { width: 100%; border-collapse: collapse; font-variant-numeric: tabular-nums; }
.timeline th { background: #94a3b80d; font-size: 10px; font-weight: 600; padding: 12px 0; }
.profile-heading { text-align: left; padding-left: 18px !important; min-width: 230px; }
.day-heading { min-width: 44px; }
.last-heading { min-width: 155px; text-align: left; padding-left: 12px !important; }
.timeline tbody tr { border-top: 1px solid #94a3b826; }
.profile-cell { padding: 12px 18px; }
.profile-link { font-size: 13px; font-weight: 650; min-height: 44px; text-align: left; }
.day-cell { text-align: center; }
.day-button { display: inline-flex; width: 100%; min-width: 44px; min-height: 56px; align-items: center; justify-content: center; border-radius: 6px; transition: background-color 150ms; }
.day-button:hover { background: #94a3b81a; }
.day-bar { width: 7px; height: 29px; border-radius: 4px; }
.day-bar.empty { height: 15px; opacity: .3; }
.last-cell { padding: 12px; }
.legend { display: flex; align-items: center; flex-wrap: wrap; gap: 12px; }
.legend > span { display: inline-flex; align-items: center; gap: 6px; }
.legend-bar { display: inline-block; width: 4px; height: 13px; border-radius: 2px; }
.run-detail { display: flex; align-items: center; gap: 12px; border-top: 1px solid #94a3b826; padding: 12px 0; margin-top: 10px; }
.run-stripe { align-self: stretch; width: 4px; flex-shrink: 0; border-radius: 3px; }
.empty-table { text-align: center; padding: 40px; font-size: 13px; }
.backup-dashboard button:focus-visible { outline: 2px solid #3b82f6; outline-offset: 2px; }
@media (max-width: 700px) { .dashboard-header { padding: 18px; flex-wrap: wrap; } .dashboard-body { padding: 16px; } .summary-grid { grid-template-columns: repeat(2, 1fr); } .backup-dashboard h2 { font-size: 23px; } }
@media (prefers-reduced-motion: reduce) { .backup-dashboard button { transition: none; } }
</style>
