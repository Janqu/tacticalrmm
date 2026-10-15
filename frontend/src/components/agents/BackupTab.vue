<template>
  <div v-if="!selectedAgent" class="p-2">No agent selected</div>
  <div v-else class="space-y-4">
    <section class="rounded-md border bg-background">
      <div class="flex items-center justify-between gap-3 border-b p-3">
        <div>
          <h3 class="text-sm font-semibold">Backup-Profile</h3>
          <p class="text-xs text-muted-foreground">Dateien, Datenbanken, Windows-Systemimages, ZFS-Datasets und Proxmox-Gäste sichern.</p>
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
              <th class="px-3 py-2 text-left font-medium">Nächster Lauf</th>
              <th class="px-3 py-2 text-left font-medium">Letzter Lauf</th>
              <th class="px-3 py-2 text-right font-medium"></th>
            </tr>
          </thead>
          <tbody class="divide-y">
            <tr v-if="!profiles.length">
              <td colspan="7" class="px-3 py-8 text-center text-muted-foreground">
                Keine Backup-Profile
              </td>
            </tr>
            <tr v-for="profile in profiles" :key="profile.id" class="hover:bg-muted/35">
              <td class="px-3 py-2 font-medium">
                <div>{{ profile.name }}</div>
                <div v-if="profile.storage_name" class="text-xs font-normal text-muted-foreground">{{ profile.storage_name }}</div>
              </td>
              <td class="px-3 py-2">
                <div class="flex flex-wrap items-center gap-1">
                  <Badge :variant="profile.enabled ? 'success' : 'secondary'">
                    {{ profile.enabled ? "Aktiv" : "Aus" }}
                  </Badge>
                  <Badge v-if="profile.vss_mode === 'required'" variant="info" title="Sicherung aus Schattenkopie">VSS</Badge>
                  <Badge
                    v-if="!profile.recovery_ready"
                    variant="warning"
                    title="Ohne Notfallschlüssel ist nach einem Geräteverlust keine Wiederherstellung möglich"
                  >
                    Kein Schlüssel
                  </Badge>
                  <Badge v-if="profile.replica_agent" variant="secondary" :title="`Kopie auf ${profile.replica_hostname || profile.replica_agent}`">
                    {{ profile.replica_mode === "lan" ? "LAN" : "Kopie" }}
                  </Badge>
                </div>
              </td>
              <td class="max-w-[360px] truncate px-3 py-2 text-muted-foreground">
                {{ (profile.paths || []).join(", ") }}
              </td>
              <td class="px-3 py-2">{{ formatSchedule(profile.schedule) }}</td>
              <td class="px-3 py-2 text-xs text-muted-foreground">
                {{ profile.enabled && profile.next_run_at ? formatDate(profile.next_run_at) : "–" }}
              </td>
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
                <UiButton variant="ghost" size="icon" aria-label="recovery key" @click="keyProfile = profile">
                  <KeyRound class="h-4 w-4" />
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
              <td class="px-3 py-2 text-right tabular-nums">{{ run.files || 0 }}</td>
              <td class="px-3 py-2 text-right tabular-nums">
                <div>{{ bytes(run.bytes_uploaded) }}</div>
                <div v-if="run.bytes_reused > 0" class="text-xs text-muted-foreground">{{ bytes(run.bytes_reused) }} wiederverwendet</div>
              </td>
              <td :class="['max-w-[260px] truncate px-3 py-2', run.error ? 'text-destructive' : 'text-muted-foreground']">
                {{ run.error || run.log_tail }}
              </td>
              <td class="px-3 py-2 text-right">
                <UiButton v-if="run.status === 'success'" variant="ghost" size="sm" @click="restoreRun = run">
                  <RotateCcw class="h-4 w-4" />Dateien / Restore
                </UiButton>
                <UiButton v-else-if="isActiveRun(run)" variant="ghost" size="sm" @click="cancelRun(run)">
                  <CircleStop class="h-4 w-4" />Abbrechen
                </UiButton>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>

    <BackupRestoreDialog v-if="restoreRun" :key="restoreRun.id" :run="restoreRun" @close="restoreRun = null" />

    <BackupKeyDialog
      v-if="keyProfile"
      :key="`key-${keyProfile.id}`"
      :profile="keyProfile"
      @saved="load"
      @close="keyProfile = null"
    />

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
            <label class="text-sm font-medium" for="backup-paths">Backup-Quellen</label>
            <UiButton variant="outline" size="sm" type="button" :disabled="sourcesLoading" @click="loadSources">
              <HardDrive class="h-4 w-4" />{{ sourcesLoading ? "Lade..." : "Vom Gerät laden" }}
            </UiButton>
          </div>
          <div v-if="sources.length" class="space-y-2 rounded-lg border p-3" :aria-busy="sourcesLoading">
            <div class="flex flex-wrap items-center gap-2">
              <Input v-model="sourceSearch" class="min-w-40 flex-1" aria-label="Backup-Quellen durchsuchen" placeholder="Quelle oder Pfad suchen…" />
              <select v-model="sourceType" aria-label="Quellentyp" class="min-h-11 rounded-md border border-input bg-background px-3 text-sm">
                <option value="">Alle Typen</option>
                <option value="files">Dateien / Laufwerke</option>
                <option value="database">Datenbanken</option>
                <option value="image">Systemimages</option>
                <option value="zfs">ZFS</option>
                <option value="proxmox">Proxmox</option>
              </select>
              <span class="text-xs tabular-nums text-muted-foreground" aria-live="polite">{{ visibleSources.length }} Quellen · {{ selectedSources.length }} gewählt</span>
            </div>
            <p v-for="(notice, index) in sourceNotices" :key="index" role="status" class="rounded-md border border-destructive/30 p-3 text-sm text-destructive">
              {{ notice.label }}: {{ notice.problem }}
            </p>
            <div class="max-h-64 space-y-1 overflow-auto">
              <div v-for="source in visibleSources" :key="source.path" class="flex flex-wrap items-start gap-2 rounded-md p-2 hover:bg-muted/50">
                <label class="flex min-h-11 min-w-0 flex-1 cursor-pointer items-start gap-3 py-2">
                  <input v-model="selectedSources" type="checkbox" class="mt-1 h-4 w-4 shrink-0 rounded border-input focus-visible:ring-2 focus-visible:ring-ring" :value="source.path" :disabled="Boolean(source.problem) && !selectedSources.includes(source.path)" @change="syncSelectedSources" />
                  <span class="min-w-0 flex-1">
                    <span class="flex items-center gap-2 font-medium">
                      <Folder v-if="source.kind === 'folder'" aria-hidden="true" class="h-4 w-4 shrink-0" />
                      <Database v-else-if="source.kind === 'database'" aria-hidden="true" class="h-4 w-4 shrink-0" />
                      <HardDrive v-else aria-hidden="true" class="h-4 w-4 shrink-0" />
                      {{ source.label || source.path }}
                    </span>
                    <span class="block break-all text-xs text-muted-foreground">{{ source.path }}</span>
                    <span v-if="source.problem" class="mt-1 block text-xs text-destructive">Nicht verfügbar: {{ source.problem }}</span>
                  </span>
                </label>
                <UiButton v-if="['folder', 'drive'].includes(source.kind)" variant="ghost" size="sm" type="button" class="min-h-11" :disabled="sourcesLoading" @click="browsePath(source.path)">Öffnen</UiButton>
              </div>
              <p v-if="!visibleSources.length" class="px-2 py-5 text-center text-sm text-muted-foreground">Keine passenden Quellen. Suche oder Typfilter anpassen.</p>
            </div>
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
          <textarea id="backup-paths" v-model="editor.paths" class="min-h-20 w-full rounded-md border border-input bg-background px-3 py-2 text-sm shadow-xs outline-none focus:ring-2 focus:ring-ring" placeholder="C:\\Daten" @input="syncSourceSelection"></textarea>
        </div>

        <p v-if="(editor.paths || '').includes('proxmox:')" class="rounded-md border bg-muted/30 p-3 text-xs text-muted-foreground">
          Proxmox sichert die ausgewählten Gäste im Snapshot-Modus. Pro Gast wird vorübergehend Platz für ein vollständiges Archiv auf dem Host benötigt.
          LXC-Bind- und Geräte-Mounts sind nicht enthalten; zusätzliche Volume-Mounts benötigen in Proxmox die Option „Backup“.
          Ausschlüsse unten gelten nur für Datei-Quellen. Die Wiederherstellung liefert ein Archiv für qmrestore (VM) oder pct restore (LXC).
        </p>

        <p class="text-xs text-muted-foreground">Datenbank- und Image-Quellen werden auf dem Gerät in native-sources.json eingerichtet und über „Vom Gerät laden“ ausgewählt. Zugangsdaten bleiben auf dem Gerät.</p>
        <p v-if="(editor.paths || '').includes('database:')" class="rounded-md border bg-muted/30 p-3 text-xs text-muted-foreground">
          Pro Quelle wird ein vollständiges Datenbank-Archiv erstellt. MariaDB/MySQL sperrt Schreibzugriffe während des Exports; PostgreSQL sichert eine Datenbank ohne globale Rollen. MSSQL benötigt eine lokale Instanz.
          Restore liefert das Archiv für den Import mit dem jeweiligen Datenbank-Werkzeug. Ausschlüsse gelten nur für Dateien.
        </p>
        <p v-if="(editor.paths || '').includes('image:')" class="rounded-md border bg-muted/30 p-3 text-xs text-muted-foreground">
          Windows sichert alle systemkritischen Volumes mit wbadmin. Ein eingerichtetes UNC-Zwischenziel mit ausreichend Platz ist erforderlich.
          Zusätzliche Datenlaufwerke sind nicht enthalten. Restore liefert die vollständige WindowsImageBackup-Struktur für die Windows-Wiederherstellungsumgebung.
          Ein Abbruch wartet auf das Ende der Windows-Sicherung, bevor temporäre Daten entfernt werden.
        </p>
        <p v-if="(editor.paths || '').includes('zfs:')" class="rounded-md border bg-muted/30 p-3 text-xs text-muted-foreground">
          ZFS sichert jedes gewählte Dataset oder Zvol als eigenen Snapshot mit vollständigem Send-Stream. Untergeordnete Datasets müssen einzeln ausgewählt werden.
          Verschlüsselte Datasets behalten ihre ZFS-Verschlüsselung; deren Schlüssel separat aufbewahren. Restore liefert eine .zfs-Datei für zfs receive in ein neues Dataset.
          Auf dem Host wird Platz für den vollständigen Stream benötigt. Laufende Datenbanken zusätzlich nativ sichern oder über Backup-Hooks anhalten.
        </p>

        <label class="space-y-1 text-sm">
          <span>Ausschlüsse</span>
          <textarea v-model="editor.excludes" class="min-h-16 w-full rounded-md border border-input bg-background px-3 py-2 text-sm shadow-xs outline-none focus:ring-2 focus:ring-ring" placeholder="*.tmp"></textarea>
        </label>

        <fieldset class="space-y-3 rounded-md border p-3">
          <legend class="px-1 text-sm font-medium">Zeitplan</legend>
          <div class="grid gap-3 sm:grid-cols-2">
            <label class="space-y-1 text-sm">
              <span>Intervall</span>
              <select v-model="editor.schedule_kind" class="h-9 w-full rounded-md border border-input bg-background px-3 text-sm">
                <option v-for="option in scheduleOptions" :key="option.value" :value="option.value">{{ option.label }}</option>
              </select>
            </label>
            <label v-if="editor.schedule_kind && editor.schedule_kind !== 'hourly'" class="space-y-1 text-sm">
              <span>Uhrzeit</span>
              <Input v-model="editor.schedule_time" type="time" required />
            </label>
          </div>

          <label v-if="editor.schedule_kind && editor.schedule_kind !== 'hourly'" class="space-y-1 text-sm">
            <span>Zeitzone</span>
            <select v-model="editor.schedule_timezone" class="h-9 w-full rounded-md border border-input bg-background px-3 text-sm">
              <option v-for="zone in timezoneOptions" :key="zone" :value="zone">{{ zone }}</option>
            </select>
            <span class="block text-xs text-muted-foreground">Sommer- und Winterzeit folgen dieser Zone; gespeichert und angezeigt wird der Lauf in UTC.</span>
          </label>

          <div v-if="editor.schedule_kind === 'weekly'" class="space-y-1 text-sm">
            <span class="font-medium">Wochentage</span>
            <div class="flex flex-wrap gap-2">
              <label v-for="day in weekdayOptions" :key="day.value" class="flex min-h-11 items-center gap-2 rounded-md border px-3">
                <input v-model="editor.schedule_weekdays" type="checkbox" :value="day.value" class="h-4 w-4 rounded border-input" />
                {{ day.label }}
              </label>
            </div>
          </div>

          <div v-if="editor.schedule_kind === 'monthly'" class="grid gap-3 sm:grid-cols-2">
            <label class="space-y-1 text-sm">
              <span>Monatstag</span>
              <Input v-model="editor.schedule_month_day" type="number" min="1" max="31" :disabled="editor.schedule_month_last" />
            </label>
            <label class="flex items-center gap-2 pt-6 text-sm">
              <input v-model="editor.schedule_month_last" type="checkbox" class="h-4 w-4 rounded border-input" />
              Letzter Tag des Monats
            </label>
          </div>
          <p v-if="editor.schedule_kind === 'monthly'" class="text-xs text-muted-foreground">
            Kürzere Monate laufen am letzten Tag, wenn der gewählte Tag fehlt.
          </p>
        </fieldset>

        <fieldset class="space-y-3 rounded-md border p-3">
          <legend class="px-1 text-sm font-medium">Schattenkopie und Ziel</legend>
          <label class="flex items-start gap-2 text-sm">
            <input
              :checked="editor.vss_mode === 'required'"
              type="checkbox"
              class="mt-1 h-4 w-4 rounded border-input"
              @change="editor.vss_mode = $event.target.checked ? 'required' : 'off'"
            />
            <span>
              Aus Schattenkopie sichern (VSS)
              <span class="block text-xs text-muted-foreground">
                Nur Windows und nur lokale Laufwerkspfade. Offene Dateien werden konsistent gelesen; kann der Agent keine
                Schattenkopie anlegen, bricht der Lauf ab statt auf Live-Dateien auszuweichen. Native Exporte brauchen das nicht.
              </span>
            </span>
          </label>

          <label class="space-y-1 text-sm">
            <span>Speicherziel</span>
            <select v-model="editor.storage" class="h-9 w-full rounded-md border border-input bg-background px-3 text-sm">
              <option :value="null">Standard (Serverspeicher)</option>
              <option v-for="storage in storages" :key="storage.id" :value="storage.id">{{ storage.name }}</option>
            </select>
            <span v-if="!storages.length" class="block text-xs text-muted-foreground">
              Keine benannten Ziele verfügbar oder keine Berechtigung für die Speicherverwaltung.
            </span>
          </label>
        </fieldset>

        <fieldset class="space-y-3 rounded-md border p-3">
          <legend class="px-1 text-sm font-medium">Zweitkopie</legend>
          <div class="grid gap-3 sm:grid-cols-2">
            <label class="space-y-1 text-sm">
              <span>Kopie auf Gerät</span>
              <select v-model="editor.replica_agent" class="h-9 w-full rounded-md border border-input bg-background px-3 text-sm">
                <option value="">Keine Zweitkopie</option>
                <option v-for="candidate in replicaAgents" :key="candidate.agent_id" :value="candidate.agent_id">
                  {{ candidate.hostname }}
                </option>
              </select>
            </label>
            <label v-if="editor.replica_agent" class="space-y-1 text-sm">
              <span>Übertragung</span>
              <select v-model="editor.replica_mode" class="h-9 w-full rounded-md border border-input bg-background px-3 text-sm">
                <option value="server">Über den Server</option>
                <option value="lan">Direkt im LAN</option>
              </select>
            </label>
          </div>
          <label v-if="editor.replica_agent" class="space-y-1 text-sm">
            <span>Zielpfad auf dem Gerät</span>
            <Input v-model="editor.replica_path" placeholder="D:\\Backups" />
          </label>
          <p v-if="editor.replica_agent && !replicaAgents.length" class="text-xs text-muted-foreground">
            Gespeichertes Zielgerät bleibt erhalten; die Auswahlliste benötigt Rechte zur Standortverwaltung.
          </p>
        </fieldset>

        <fieldset class="space-y-3 rounded-md border p-3">
          <legend class="px-1 text-sm font-medium">Aufbewahrung</legend>
          <div class="grid gap-3 sm:grid-cols-2">
            <label class="space-y-1 text-sm">
              <span>Regel</span>
              <select v-model="editor.retention_mode" class="h-9 w-full rounded-md border border-input bg-background px-3 text-sm">
                <option value="days">Nach Tagen</option>
                <option value="versions">Nach Sicherungsständen</option>
              </select>
            </label>
            <label v-if="editor.retention_mode === 'versions'" class="space-y-1 text-sm">
              <span>Stände behalten (1-10000)</span>
              <Input v-model="editor.retention_versions" type="number" min="1" max="10000" />
            </label>
            <label v-else class="space-y-1 text-sm">
              <span>Tage behalten</span>
              <Input v-model="editor.retention_days" type="number" min="1" max="3650" />
            </label>
          </div>
          <label class="space-y-1 text-sm">
            <span>Chunk Bytes (0,25-10 MiB)</span>
            <Input v-model="editor.chunk_bytes" type="number" min="262144" max="10485760" />
          </label>
        </fieldset>

        <p v-if="editorError" role="alert" class="rounded-md border border-destructive/30 p-3 text-sm text-destructive">{{ editorError }}</p>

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
import { CircleStop, Database, Folder, HardDrive, KeyRound, LoaderCircle, Pencil, Play, Plus, RefreshCw, RotateCcw, Save, Trash2 } from "lucide-vue-next";
import {
  browseBackupSource,
  cancelBackupRun,
  editBackupProfile,
  fetchBackupProfiles,
  fetchBackupRuns,
  fetchBackupReplicaAgents,
  fetchBackupSources,
  fetchBackupStorages,
  removeBackupProfile,
  saveBackupProfile,
  startBackupProfile,
} from "@/api/qdtBackup";
import { useClientsStore, useConfigStore, useDashboardStore } from "@/stores";
import { notifySuccess } from "@/utils/notify";
import Badge from "@/components/ui/Badge.vue";
import Dialog from "@/components/ui/Dialog.vue";
import Input from "@/components/ui/Input.vue";
import UiButton from "@/components/ui/Button.vue";
import BackupRestoreDialog from "@/components/agents/BackupRestoreDialog.vue";
import BackupKeyDialog from "@/components/agents/BackupKeyDialog.vue";

const scheduleOptions = [
  { label: "Aus", value: "" },
  { label: "Stündlich", value: "hourly" },
  { label: "Täglich", value: "daily" },
  { label: "Wöchentlich", value: "weekly" },
  { label: "Monatlich", value: "monthly" },
];

const selectedAgent = computed(() => useClientsStore().selectedRow);
const tabHeight = computed(() => useDashboardStore().tabHeight);
const formatDate = computed(() => useConfigStore().formatDate);
const loading = ref(false);
const profiles = ref([]);
const runs = ref([]);
const restoreRun = ref(null);
const keyProfile = ref(null);
const showEditor = ref(false);
const editingProfile = ref(null);
const editor = ref({});
const sources = ref([]);
const selectedSources = ref([]);
const sourcesLoading = ref(false);
const sourceSearch = ref("");
const sourceType = ref("");
const sourceNotices = computed(() => sources.value.filter((source) => !source.path && source.problem));
const visibleSources = computed(() => sources.value.filter((source) => {
  if (!source.path) return false;
  const type = ["folder", "drive"].includes(source.kind) ? "files" : source.kind?.startsWith("proxmox_") ? "proxmox" : source.kind;
  const query = sourceSearch.value.trim().toLocaleLowerCase();
  return (!sourceType.value || sourceType.value === type) && `${source.label || ""} ${source.path}`.toLocaleLowerCase().includes(query);
}));
let sourceRequest = 0;
let loadRequest = 0;
const browsePathValue = ref("");
const browseEntries = ref([]);
const storages = ref([]);
const replicaAgents = ref([]);
const editorError = ref("");
const weekdayOptions = [
  { value: 1, label: "Mo" },
  { value: 2, label: "Di" },
  { value: 3, label: "Mi" },
  { value: 4, label: "Do" },
  { value: 5, label: "Fr" },
  { value: 6, label: "Sa" },
  { value: 7, label: "So" },
];
// The current value stays selectable even when the browser lists no zones.
const timezoneOptions = computed(() => {
  let zones = [];
  try {
    zones = Intl.supportedValuesOf("timeZone");
  } catch {
    zones = ["UTC", "Europe/Berlin", "Europe/Vienna", "Europe/Zurich"];
  }
  const current = editor.value.schedule_timezone;
  return Array.from(new Set([...(current ? [current] : []), "UTC", localTimezone(), ...zones]));
});
const parentPath = computed(() => backupParentPath(browsePathValue.value));
let pollTimer = 0;

async function load() {
  const agent = selectedAgent.value;
  const request = ++loadRequest;
  if (!agent) { profiles.value = []; runs.value = []; loading.value = false; syncPolling(); return; }
  loading.value = true;
  try {
    const [nextProfiles, nextRuns] = await Promise.all([
      fetchBackupProfiles({ agent }),
      fetchBackupRuns({ agent, limit: 100 }),
    ]);
    if (request !== loadRequest || agent !== selectedAgent.value) return;
    profiles.value = nextProfiles;
    runs.value = nextRuns;
  } finally {
    if (request === loadRequest) {
      loading.value = false;
      syncPolling();
    }
  }
}

function openProfile(profile = null) {
  sourceRequest++;
  sourcesLoading.value = false;
  sourceSearch.value = "";
  sourceType.value = "";
  editingProfile.value = profile;
  const paths = profile?.paths || [];
  editor.value = {
    name: profile?.name || "Default",
    enabled: profile?.enabled ?? true,
    paths: paths.join("\n"),
    excludes: (profile?.excludes || []).join("\n"),
    ...parseSchedule(profile?.schedule || ""),
    retention_mode: profile?.retention_mode || "days",
    retention_days: profile?.retention_days || 30,
    retention_versions: profile?.retention_versions || 30,
    chunk_bytes: profile?.chunk_bytes || 8 * 1024 * 1024,
    vss_mode: profile?.vss_mode || "off",
    storage: profile?.storage ?? null,
    replica_agent: profile?.replica_agent || "",
    replica_path: profile?.replica_path || "",
    replica_mode: profile?.replica_mode || "server",
  };
  editorError.value = "";
  loadEditorOptions();
  selectedSources.value = [...paths];
  sources.value = [];
  browsePathValue.value = "";
  browseEntries.value = [];
  showEditor.value = true;
}

// Storages need core-settings rights, replica agents site rights: a role
// without them keeps the stored value instead of losing the editor.
async function loadEditorOptions() {
  const [storageResult, replicaResult] = await Promise.allSettled([
    fetchBackupStorages(),
    fetchBackupReplicaAgents(),
  ]);
  storages.value = storageResult.status === "fulfilled" && Array.isArray(storageResult.value) ? storageResult.value : [];
  replicaAgents.value = replicaResult.status === "fulfilled" && Array.isArray(replicaResult.value) ? replicaResult.value : [];
}

async function cancelRun(run) {
  if (!isActiveRun(run)) return;
  await cancelBackupRun(run.id);
  notifySuccess("Abbruch angefordert");
  await load();
}

async function loadSources() {
  const request = ++sourceRequest;
  const agent = selectedAgent.value;
  sourcesLoading.value = true;
  try {
    const result = await fetchBackupSources(agent);
    if (request !== sourceRequest || agent !== selectedAgent.value) return;
    sources.value = result;
    syncSourceSelection();
  } finally {
    if (request === sourceRequest) sourcesLoading.value = false;
  }
}

function syncSourceSelection() {
  const available = new Set(sources.value.filter((source) => source.path).map((source) => source.path));
  selectedSources.value = lines(editor.value.paths).filter((path) => available.has(path));
}

function syncSelectedSources() {
  const available = new Set(sources.value.map((source) => source.path));
  const manual = lines(editor.value.paths).filter((path) => !available.has(path));
  editor.value.paths = Array.from(new Set([...manual, ...selectedSources.value])).join("\n");
}

async function browsePath(path) {
  const request = ++sourceRequest;
  const agent = selectedAgent.value;
  sourcesLoading.value = true;
  try {
    const result = await browseBackupSource(agent, path);
    if (request !== sourceRequest || agent !== selectedAgent.value) return;
    browsePathValue.value = path;
    browseEntries.value = result;
  } finally {
    if (request === sourceRequest) sourcesLoading.value = false;
  }
}

function addPath(path) {
  editor.value.paths = Array.from(new Set([...lines(editor.value.paths), path])).join("\n");
  if (!selectedSources.value.includes(path)) selectedSources.value = [...selectedSources.value, path];
}

async function saveProfile() {
  const problem = scheduleProblem(editor.value);
  editorError.value = problem;
  if (problem) return;
  const profile = editingProfile.value;
  const agent = selectedAgent.value;
  const draft = editor.value;
  const payload = {
    agent,
    name: editor.value.name,
    enabled: editor.value.enabled,
    paths: lines(editor.value.paths),
    excludes: lines(editor.value.excludes),
    schedule: buildSchedule(editor.value),
    retention_mode: editor.value.retention_mode || "days",
    retention_days: Number(editor.value.retention_days || 30),
    retention_versions: Number(editor.value.retention_versions || 30),
    chunk_bytes: Number(editor.value.chunk_bytes || 8 * 1024 * 1024),
    vss_mode: editor.value.vss_mode === "required" ? "required" : "off",
    storage: editor.value.storage || null,
    replica_agent: editor.value.replica_agent || "",
    replica_path: editor.value.replica_path || "",
    replica_mode: editor.value.replica_mode || "server",
    expected_version: profile?.version,
  };
  if (profile) await editBackupProfile(profile.id, payload);
  else await saveBackupProfile(payload);
  if (agent !== selectedAgent.value || draft !== editor.value) return;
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

function lines(value) {
  return String(value || "").split("\n").map((x) => x.trim()).filter(Boolean);
}

function localTimezone() {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  } catch {
    return "UTC";
  }
}

// Legacy profiles were stored as plain strings and are interpreted as UTC by
// the API. They keep UTC on edit, so opening an old profile never shifts the
// hour it already runs at.
function parseSchedule(schedule) {
  const value = String(schedule || "").trim();
  const base = { schedule_kind: "", schedule_time: "02:00", schedule_timezone: localTimezone(), schedule_weekdays: [], schedule_month_day: 1, schedule_month_last: false };
  if (!value) return base;
  if (value.startsWith("{")) {
    let calendar;
    try {
      calendar = JSON.parse(value);
    } catch {
      return base;
    }
    const day = Number(calendar.month_day);
    return {
      schedule_kind: ["hourly", "daily", "weekly", "monthly"].includes(calendar.kind) ? calendar.kind : "",
      schedule_time: /^\d\d:\d\d$/.test(calendar.time || "") ? calendar.time : "02:00",
      schedule_timezone: calendar.timezone || "UTC",
      schedule_weekdays: Array.isArray(calendar.weekdays) ? calendar.weekdays.filter((entry) => Number(entry) >= 1 && Number(entry) <= 7).map(Number) : [],
      schedule_month_day: Number.isFinite(day) && day > 0 ? Math.min(day, 31) : 1,
      schedule_month_last: day === 0,
    };
  }
  if (value === "hourly") return { ...base, schedule_kind: "hourly", schedule_timezone: "UTC" };
  if (value.startsWith("daily ")) return { ...base, schedule_kind: "daily", schedule_time: value.slice(6) || "02:00", schedule_timezone: "UTC" };
  if (/^\d\d:\d\d$/.test(value)) return { ...base, schedule_kind: "daily", schedule_time: value, schedule_timezone: "UTC" };
  return base;
}

function buildSchedule(value) {
  const kind = value.schedule_kind;
  if (!kind) return "";
  const calendar = { kind, time: kind === "hourly" ? "00:00" : value.schedule_time || "02:00", timezone: value.schedule_timezone || "UTC" };
  if (kind === "weekly") {
    calendar.weekdays = Array.from(new Set((value.schedule_weekdays || []).map(Number))).filter((day) => day >= 1 && day <= 7).sort((a, b) => a - b);
  }
  if (kind === "monthly") {
    // 0 means the last day of the month, whatever its length.
    calendar.month_day = value.schedule_month_last ? 0 : Number(value.schedule_month_day || 1);
  }
  return JSON.stringify(calendar);
}

function formatSchedule(schedule) {
  const value = String(schedule || "").trim();
  if (!value) return "Aus";
  if (!value.startsWith("{")) {
    if (value === "hourly") return "Stündlich";
    if (value.startsWith("daily ")) return `Täglich ${value.slice(6)} · UTC`;
    if (/^\d\d:\d\d$/.test(value)) return `Täglich ${value} · UTC`;
    return value;
  }
  const parsed = parseSchedule(value);
  const names = ["Mo", "Di", "Mi", "Do", "Fr", "Sa", "So"];
  if (parsed.schedule_kind === "hourly") return "Stündlich";
  if (!parsed.schedule_kind) return "Aus";
  let label = `Täglich ${parsed.schedule_time}`;
  if (parsed.schedule_kind === "weekly") {
    const days = parsed.schedule_weekdays.map((day) => names[day - 1]).join(", ");
    label = `${days || "Kein Tag"} ${parsed.schedule_time}`;
  }
  if (parsed.schedule_kind === "monthly") {
    label = `Monatlich ${parsed.schedule_month_last ? "am letzten Tag" : `am ${parsed.schedule_month_day}.`} ${parsed.schedule_time}`;
  }
  return `${label} · ${parsed.schedule_timezone}`;
}

function scheduleProblem(value) {
  if (value.schedule_kind === "weekly" && !(value.schedule_weekdays || []).length) {
    return "Mindestens einen Wochentag auswählen.";
  }
  return "";
}

function bytes(value) {
  let n = Number(value || 0);
  if (!Number.isFinite(n) || n < 0) return "0 B";
  if (n < 1024) return `${n} B`;
  const units = ["B", "KiB", "MiB", "GiB", "TiB", "PiB"];
  let unit = 0;
  while (n >= 1024 && unit < units.length - 1) { n /= 1024; unit++; }
  return `${n.toFixed(1)} ${units[unit]}`;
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
    canceled: "Abgebrochen",
  }[status] || status;
}

function statusVariant(status) {
  return {
    queued: "warning",
    running: "info",
    success: "success",
    failed: "destructive",
    canceled: "secondary",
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

watch(selectedAgent, () => {
  sourceRequest++;
  showEditor.value = false;
  sourcesLoading.value = false;
  sources.value = [];
  profiles.value = [];
  runs.value = [];
  restoreRun.value = null;
  keyProfile.value = null;
  load();
});
onMounted(load);
onUnmounted(() => {
  sourceRequest++;
  loadRequest++;
  if (pollTimer) window.clearInterval(pollTimer);
});
</script>
