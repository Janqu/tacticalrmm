<template>
  <div v-if="!selectedAgent" class="p-2">No agent selected</div>
  <div v-else class="space-y-4">
    <section class="rounded-md border bg-background">
      <div class="flex items-center justify-between gap-3 border-b p-3">
        <div>
          <h3 class="text-sm font-semibold">Backup-Profile</h3>
          <p class="text-xs text-muted-foreground">Ordner und Laufwerke dieses Geräts sichern.</p>
        </div>
        <div class="flex gap-2">
          <UiButton variant="ghost" size="icon" aria-label="refresh" @click="load">
            <RefreshCw class="h-4 w-4" />
          </UiButton>
          <UiButton variant="outline" @click="openProfile()">
            <Plus class="h-4 w-4" />Profil
          </UiButton>
        </div>
      </div>

      <div class="overflow-auto" :style="{ maxHeight: tabHeight }">
        <table class="w-full min-w-[760px] text-sm">
          <thead class="sticky top-0 bg-muted/60 text-xs text-muted-foreground">
            <tr>
              <th class="px-3 py-2 text-left font-medium">Name</th>
              <th class="px-3 py-2 text-left font-medium">Status</th>
              <th class="px-3 py-2 text-left font-medium">Pfade</th>
              <th class="px-3 py-2 text-left font-medium">Zeitplan</th>
              <th class="px-3 py-2 text-left font-medium">Letzter Lauf</th>
              <th class="px-3 py-2 text-right font-medium"></th>
            </tr>
          </thead>
          <tbody class="divide-y">
            <tr v-if="!profiles.length">
              <td colspan="6" class="px-3 py-8 text-center text-muted-foreground">
                Keine Backup-Profile
              </td>
            </tr>
            <tr v-for="profile in profiles" :key="profile.id" class="hover:bg-muted/35">
              <td class="px-3 py-2 font-medium">{{ profile.name }}</td>
              <td class="px-3 py-2">
                <Badge :variant="profile.enabled ? 'success' : 'secondary'">
                  {{ profile.enabled ? "Aktiv" : "Aus" }}
                </Badge>
              </td>
              <td class="max-w-[360px] truncate px-3 py-2 text-muted-foreground">
                {{ (profile.paths || []).join(", ") }}
              </td>
              <td class="px-3 py-2">{{ formatSchedule(profile.schedule) }}</td>
              <td class="px-3 py-2">
                <div v-if="lastRun(profile)" class="flex items-center gap-2">
                  <Badge :variant="statusVariant(lastRun(profile).status)" class="gap-1">
                    <LoaderCircle v-if="isActiveRun(lastRun(profile))" class="h-3 w-3 animate-spin" />
                    {{ statusLabel(lastRun(profile).status) }}
                  </Badge>
                  <span class="text-xs text-muted-foreground">{{ formatDate(lastRun(profile).created_at) }}</span>
                </div>
                <span v-else class="text-xs text-muted-foreground">Noch nie</span>
              </td>
              <td class="px-3 py-2 text-right">
                <UiButton variant="ghost" size="icon" aria-label="start backup" :disabled="profileHasActiveRun(profile)" @click="start(profile)">
                  <Play class="h-4 w-4" />
                </UiButton>
                <UiButton variant="ghost" size="icon" aria-label="edit profile" @click="openProfile(profile)">
                  <Pencil class="h-4 w-4" />
                </UiButton>
                <UiButton variant="ghost" size="icon" aria-label="delete profile" :disabled="profileHasActiveRun(profile)" @click="removeProfile(profile)">
                  <Trash2 class="h-4 w-4" />
                </UiButton>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>

    <section class="rounded-md border bg-background">
      <div class="border-b p-3">
        <h3 class="text-sm font-semibold">Backup-Läufe</h3>
      </div>
      <div class="overflow-auto">
        <table class="w-full min-w-[860px] text-sm">
          <thead class="bg-muted/60 text-xs text-muted-foreground">
            <tr>
              <th class="px-3 py-2 text-left font-medium">Zeit</th>
              <th class="px-3 py-2 text-left font-medium">Profil</th>
              <th class="px-3 py-2 text-left font-medium">Status</th>
              <th class="px-3 py-2 text-right font-medium">Dateien</th>
              <th class="px-3 py-2 text-right font-medium">Upload</th>
              <th class="px-3 py-2 text-left font-medium">Aktivität</th>
              <th class="px-3 py-2 text-right font-medium"></th>
            </tr>
          </thead>
          <tbody class="divide-y">
            <tr v-if="!runs.length">
              <td colspan="7" class="px-3 py-8 text-center text-muted-foreground">
                Noch keine Backup-Läufe.
              </td>
            </tr>
            <tr v-for="run in runs" :key="run.id" class="hover:bg-muted/35">
              <td class="px-3 py-2">{{ formatDate(run.created_at) }}</td>
              <td class="px-3 py-2">{{ run.profile_name }}</td>
              <td class="px-3 py-2">
                <Badge :variant="statusVariant(run.status)" class="gap-1">
                  <LoaderCircle v-if="isActiveRun(run)" class="h-3 w-3 animate-spin" />
                  {{ statusLabel(run.status) }}
                </Badge>
              </td>
              <td class="px-3 py-2 text-right">{{ run.files || 0 }}</td>
              <td class="px-3 py-2 text-right">{{ bytes(run.bytes_uploaded) }}</td>
              <td :class="['max-w-[260px] truncate px-3 py-2', run.error ? 'text-destructive' : 'text-muted-foreground']">
                {{ run.error || run.log_tail }}
              </td>
              <td class="px-3 py-2 text-right">
                <UiButton v-if="run.status === 'success'" variant="ghost" size="icon" aria-label="restore backup" @click="restore(run)">
                  <RotateCcw class="h-4 w-4" />
                </UiButton>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>

    <Dialog v-model:open="showEditor" :title="editingProfile ? 'Backup-Profil bearbeiten' : 'Backup-Profil'">
      <form class="space-y-4" @submit.prevent="saveProfile">
        <label class="space-y-1 text-sm">
          <span>Name</span>
          <Input v-model="editor.name" required />
        </label>

        <label class="flex items-center gap-2 text-sm">
          <input v-model="editor.enabled" type="checkbox" class="h-4 w-4 rounded border-input" />
          Aktiv
        </label>

        <div class="space-y-2">
          <div class="flex items-center justify-between gap-2">
            <label class="text-sm font-medium" for="backup-paths">Pfade</label>
            <UiButton variant="outline" size="sm" type="button" :disabled="sourcesLoading" @click="loadSources">
              <HardDrive class="h-4 w-4" />{{ sourcesLoading ? "Lade..." : "Vom Gerät laden" }}
            </UiButton>
          </div>
          <div v-if="sources.length" class="grid max-h-44 gap-2 overflow-auto rounded-md border p-2">
            <label v-for="source in sources" :key="source.path" class="flex items-start gap-2 rounded-sm px-2 py-1 text-sm hover:bg-muted/50">
              <input v-model="selectedSources" type="checkbox" class="mt-1 h-4 w-4 rounded border-input" :value="source.path" @change="syncSelectedSources" />
              <span class="min-w-0 flex-1">
                <span class="flex items-center gap-2 font-medium">
                  <Folder v-if="source.kind === 'folder'" class="h-4 w-4" />
                  <HardDrive v-else class="h-4 w-4" />
                  {{ source.label || source.path }}
                </span>
                <span class="block truncate text-xs text-muted-foreground">{{ source.path }}</span>
              </span>
              <span class="flex shrink-0 gap-1">
                <UiButton variant="ghost" size="sm" type="button" @click.prevent="addPath(source.path)">Übernehmen</UiButton>
                <UiButton variant="ghost" size="sm" type="button" @click.prevent="browsePath(source.path)">Öffnen</UiButton>
              </span>
            </label>
          </div>
          <div v-if="browsePathValue" class="rounded-md border">
            <div class="flex items-center justify-between gap-2 border-b px-3 py-2 text-sm">
              <span class="truncate text-muted-foreground">{{ browsePathValue }}</span>
              <UiButton variant="ghost" size="sm" type="button" :disabled="sourcesLoading || !parentPath" @click="browsePath(parentPath)">
                Zurück
              </UiButton>
            </div>
            <div class="max-h-56 overflow-auto p-2">
              <div v-if="!browseEntries.length && !sourcesLoading" class="px-2 py-6 text-center text-sm text-muted-foreground">
                Keine Unterordner gefunden.
              </div>
              <div v-for="entry in browseEntries" :key="entry.path" class="flex items-center gap-2 rounded-sm px-2 py-1 text-sm hover:bg-muted/50">
                <Folder class="h-4 w-4 shrink-0" />
                <button type="button" class="min-w-0 flex-1 truncate text-left" @click="browsePath(entry.path)">
                  {{ entry.label || entry.path }}
                </button>
                <UiButton variant="ghost" size="sm" type="button" @click="addPath(entry.path)">Übernehmen</UiButton>
              </div>
            </div>
          </div>
          <textarea id="backup-paths" v-model="editor.paths" class="min-h-20 w-full rounded-md border border-input bg-background px-3 py-2 text-sm shadow-xs outline-none focus:ring-2 focus:ring-ring" placeholder="C:\\Daten"></textarea>
        </div>

        <label class="space-y-1 text-sm">
          <span>Ausschlüsse</span>
          <textarea v-model="editor.excludes" class="min-h-16 w-full rounded-md border border-input bg-background px-3 py-2 text-sm shadow-xs outline-none focus:ring-2 focus:ring-ring" placeholder="*.tmp"></textarea>
        </label>

        <div class="grid gap-3 sm:grid-cols-2">
          <label class="space-y-1 text-sm">
            <span>Zeitplan</span>
            <select v-model="editor.schedule_mode" class="h-9 w-full rounded-md border border-input bg-background px-3 text-sm">
              <option v-for="option in scheduleOptions" :key="option.value" :value="option.value">{{ option.label }}</option>
            </select>
          </label>
          <label v-if="editor.schedule_mode === 'daily'" class="space-y-1 text-sm">
            <span>Uhrzeit</span>
            <Input v-model="editor.schedule_time" type="time" />
          </label>
        </div>

        <div class="grid gap-3 sm:grid-cols-2">
          <label class="space-y-1 text-sm">
            <span>Retention Tage</span>
            <Input v-model="editor.retention_days" type="number" min="1" />
          </label>
          <label class="space-y-1 text-sm">
            <span>Chunk Bytes (1-10 MiB)</span>
            <Input v-model="editor.chunk_bytes" type="number" min="1048576" max="10485760" />
          </label>
        </div>

        <div class="flex justify-end gap-2 pt-2">
          <UiButton variant="ghost" type="button" @click="showEditor = false">Abbrechen</UiButton>
          <UiButton type="submit"><Save class="h-4 w-4" />Speichern</UiButton>
        </div>
      </form>
    </Dialog>
  </div>
</template>

<script setup>
import { computed, onMounted, onUnmounted, ref, watch } from "vue";
import { Folder, HardDrive, LoaderCircle, Pencil, Play, Plus, RefreshCw, RotateCcw, Save, Trash2 } from "lucide-vue-next";
import {
  browseBackupSource,
  editBackupProfile,
  fetchBackupProfiles,
  fetchBackupRuns,
  fetchBackupSources,
  removeBackupProfile,
  restoreBackupRun,
  saveBackupProfile,
  startBackupProfile,
} from "@/api/qdtBackup";
import { useClientsStore, useConfigStore, useDashboardStore } from "@/stores";
import { notifySuccess } from "@/utils/notify";
import Badge from "@/components/ui/Badge.vue";
import Dialog from "@/components/ui/Dialog.vue";
import Input from "@/components/ui/Input.vue";
import UiButton from "@/components/ui/Button.vue";

const scheduleOptions = [
  { label: "Aus", value: "" },
  { label: "Stündlich", value: "hourly" },
  { label: "Täglich", value: "daily" },
];

const selectedAgent = computed(() => useClientsStore().selectedRow);
const tabHeight = computed(() => useDashboardStore().tabHeight);
const formatDate = computed(() => useConfigStore().formatDate);
const loading = ref(false);
const profiles = ref([]);
const runs = ref([]);
const showEditor = ref(false);
const editingProfile = ref(null);
const editor = ref({});
const sources = ref([]);
const selectedSources = ref([]);
const sourcesLoading = ref(false);
const browsePathValue = ref("");
const browseEntries = ref([]);
const parentPath = computed(() => backupParentPath(browsePathValue.value));
let pollTimer = 0;

async function load() {
  if (!selectedAgent.value) return;
  loading.value = true;
  try {
    const params = { agent: selectedAgent.value };
    profiles.value = await fetchBackupProfiles(params);
    runs.value = await fetchBackupRuns({ ...params, limit: 100 });
  } finally {
    loading.value = false;
    syncPolling();
  }
}

function openProfile(profile = null) {
  editingProfile.value = profile;
  const paths = profile?.paths || [];
  editor.value = {
    name: profile?.name || "Default",
    enabled: profile?.enabled ?? true,
    paths: paths.join("\n"),
    excludes: (profile?.excludes || []).join("\n"),
    ...parseSchedule(profile?.schedule || ""),
    retention_days: profile?.retention_days || 30,
    chunk_bytes: profile?.chunk_bytes || 8 * 1024 * 1024,
  };
  selectedSources.value = [...paths];
  sources.value = [];
  browsePathValue.value = "";
  browseEntries.value = [];
  showEditor.value = true;
}

async function loadSources() {
  sourcesLoading.value = true;
  try {
    sources.value = await fetchBackupSources(selectedAgent.value);
    const available = new Set(sources.value.map((source) => source.path));
    selectedSources.value = lines(editor.value.paths).filter((path) => available.has(path));
  } finally {
    sourcesLoading.value = false;
  }
}

function syncSelectedSources() {
  editor.value.paths = Array.from(new Set([...lines(editor.value.paths), ...selectedSources.value])).join("\n");
}

async function browsePath(path) {
  sourcesLoading.value = true;
  try {
    browsePathValue.value = path;
    browseEntries.value = await browseBackupSource(selectedAgent.value, path);
  } finally {
    sourcesLoading.value = false;
  }
}

function addPath(path) {
  editor.value.paths = Array.from(new Set([...lines(editor.value.paths), path])).join("\n");
  if (!selectedSources.value.includes(path)) selectedSources.value = [...selectedSources.value, path];
}

async function saveProfile() {
  const profile = editingProfile.value;
  const payload = {
    agent: selectedAgent.value,
    name: editor.value.name,
    enabled: editor.value.enabled,
    paths: lines(editor.value.paths),
    excludes: lines(editor.value.excludes),
    schedule: buildSchedule(editor.value),
    retention_days: Number(editor.value.retention_days || 30),
    chunk_bytes: Number(editor.value.chunk_bytes || 8 * 1024 * 1024),
    expected_version: profile?.version,
  };
  if (profile) await editBackupProfile(profile.id, payload);
  else await saveBackupProfile(payload);
  notifySuccess("Backup-Profil gespeichert");
  showEditor.value = false;
  await load();
}

async function start(profile) {
  if (profileHasActiveRun(profile)) return;
  await startBackupProfile(profile.id);
  notifySuccess("Backup gestartet");
  await load();
}

async function removeProfile(profile) {
  if (profileHasActiveRun(profile)) return;
  if (!window.confirm(`${profile.name} inklusive Runs und lokaler Backup-Blobs löschen?`)) return;
  await removeBackupProfile(profile.id);
  notifySuccess("Backup-Profil gelöscht");
  await load();
}

async function restore(run) {
  if (!window.confirm("Der Agent stellt in seinem Restore-Ordner wieder her. Fortfahren?")) return;
  await restoreBackupRun(run.id);
  notifySuccess("Restore gestartet");
}

function lines(value) {
  return String(value || "").split("\n").map((x) => x.trim()).filter(Boolean);
}

function parseSchedule(schedule) {
  if (schedule === "hourly") return { schedule_mode: "hourly", schedule_time: "02:00" };
  if (schedule.startsWith("daily ")) return { schedule_mode: "daily", schedule_time: schedule.slice(6) || "02:00" };
  if (/^\d\d:\d\d$/.test(schedule)) return { schedule_mode: "daily", schedule_time: schedule };
  return { schedule_mode: "", schedule_time: "02:00" };
}

function buildSchedule(value) {
  if (value.schedule_mode === "hourly") return "hourly";
  if (value.schedule_mode === "daily") return `daily ${value.schedule_time || "02:00"}`;
  return "";
}

function formatSchedule(schedule) {
  if (!schedule) return "Aus";
  if (schedule === "hourly") return "Stündlich";
  if (schedule.startsWith("daily ")) return `Täglich ${schedule.slice(6)}`;
  return schedule;
}

function bytes(value) {
  const n = Number(value || 0);
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KiB`;
  return `${(n / 1024 / 1024).toFixed(1)} MiB`;
}

function isActiveRun(run) {
  return run.status === "queued" || run.status === "running";
}

function profileHasActiveRun(profile) {
  return runs.value.some((run) => run.profile === profile.id && isActiveRun(run));
}

function lastRun(profile) {
  return runs.value.find((run) => run.profile === profile.id);
}

function statusLabel(status) {
  return {
    queued: "Wartet",
    running: "Läuft",
    success: "Fertig",
    failed: "Fehler",
  }[status] || status;
}

function statusVariant(status) {
  return {
    queued: "warning",
    running: "info",
    success: "success",
    failed: "destructive",
  }[status] || "secondary";
}

function syncPolling() {
  const shouldPoll = runs.value.some(isActiveRun);
  if (shouldPoll && !pollTimer) {
    pollTimer = window.setInterval(() => {
      if (!loading.value) load();
    }, 4000);
  }
  if (!shouldPoll && pollTimer) {
    window.clearInterval(pollTimer);
    pollTimer = 0;
  }
}

function backupParentPath(path) {
  if (!path) return "";
  const normalized = path.replace(/[\\/]+$/, "");
  if (/^[A-Za-z]:$/.test(normalized)) return "";
  const separator = normalized.includes("\\") ? "\\" : "/";
  const index = normalized.lastIndexOf(separator);
  if (index <= 0) return separator === "/" && normalized !== "/" ? "/" : "";
  return normalized.slice(0, index);
}

watch(selectedAgent, load);
onMounted(load);
onUnmounted(() => {
  if (pollTimer) window.clearInterval(pollTimer);
});
</script>
