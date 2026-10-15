<template>
  <div class="qdt-rb-root">
    <!-- HEADER BAR (analog TakeControl) -->
    <div class="qdt-rb-bar">
      <div class="qdt-rb-bar__left">
        <Tooltip :content="&quot;Zurück zur Übersicht&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="arrow_back" @click="goBack"><ArrowLeft class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
        <Terminal class="h-[20px] w-[20px] qdt-rb-bar__icon" />
        <div class="qdt-rb-bar__id">
          <div class="qdt-rb-bar__hostname">
            {{ hostname || "Verbinde…" }}
          </div>
          <div class="qdt-rb-bar__meta">
            <span v-if="client">{{ client }}</span>
            <span v-if="client && site" class="qdt-rb-bar__dot">·</span>
            <span v-if="site">{{ site }}</span>
            <span
              v-if="platform"
              class="qdt-rb-bar__dot"
              >·</span
            >
            <span v-if="platform" class="qdt-rb-bar__platform">{{
              platformLabel
            }}</span>
          </div>
        </div>
      </div>

      <div class="qdt-rb-bar__status">
        <div class="qdt-rb-pill">
          <Settings class="h-[14px] w-[14px]" />
          <span>Remote Background</span>
        </div>
      </div>

    </div>

    <!-- TABS -->
    <q-tabs
      v-model="tab"
      class="qdt-rb-tabs"
      inline-label
      align="left"
      active-color="primary"
      indicator-color="primary"
      narrow-indicator
      no-caps
    >
      <q-tab name="terminal" icon="fas fa-terminal" label="Terminal" />
      <q-tab
        name="filebrowser"
        icon="far fa-folder-open"
        label="File Browser"
      />
      <q-tab
        v-if="isWindows"
        name="services"
        icon="fas fa-cogs"
        label="Services"
      />
      <q-tab name="processes" icon="fas fa-chart-area" label="Processes" />
      <q-tab
        v-if="isWindows"
        name="eventlog"
        icon="fas fa-clipboard-list"
        label="Event Log"
      />
      <q-tab v-if="isWindows" name="registry">
        <div class="flex items-center text-weight-bold text-subtitle2">
          <component :is="`img:${registryIcon}`" class="h-[22px] w-[22px]" />
          <span class="q-ml-sm">Registry</span>
        </div>
      </q-tab>
    </q-tabs>

    <q-tab-panels v-model="tab" class="qdt-rb-panels" keep-alive>
      <q-tab-panel name="terminal" class="q-pa-none">
        <TerminalManager
          :agent_id="agent_id"
          :agentPlatform="$route.query.agentPlatform"
          :terminalDefaults="terminalDefaults"
        />
      </q-tab-panel>

      <q-tab-panel name="processes" class="q-pa-none">
        <ProcessManager :agent_id="agent_id" />
      </q-tab-panel>

      <q-tab-panel
        v-if="isWindows"
        name="services"
        class="q-pa-none"
      >
        <ServicesManager
          :agent_id="agent_id"
          :agentPlatform="$route.query.agentPlatform"
        />
      </q-tab-panel>

      <q-tab-panel
        v-if="isWindows"
        name="eventlog"
        class="q-pa-none"
      >
        <EventLogManager
          :agent_id="agent_id"
          :agentPlatform="$route.query.agentPlatform"
        />
      </q-tab-panel>

      <q-tab-panel name="filebrowser" class="q-pa-none">
        <div class="qdt-rb-files">
          <div class="qdt-rb-files__bar">
            <UiButton variant="ghost" size="icon" aria-label="Übergeordneten Ordner öffnen" :disabled="!fileParent || filesLoading || transferBusy" @click="browseFiles(fileParent)">
              <ArrowLeft class="h-4 w-4" />
            </UiButton>
            <input
              v-model="filePath"
              class="qdt-rb-files__path"
              placeholder="Root"
              aria-label="Dateipfad"
              :disabled="transferBusy"
              @keyup.enter="browseFiles(filePath)"
            />
            <UiButton variant="ghost" size="icon" aria-label="Dateiliste aktualisieren" :disabled="filesLoading || transferBusy" @click="browseFiles(filePath)">
              <RefreshCw class="h-4 w-4" />
            </UiButton>
            <UiButton variant="ghost" :disabled="filesLoading || transferBusy" @click="chooseUpload">
              <Upload class="h-4 w-4" /> Datei hochladen
            </UiButton>
            <UiButton variant="ghost" :disabled="filesLoading || transferBusy" @click="newFolder">
              <FolderPlus class="h-4 w-4" /> Neuer Ordner
            </UiButton>
            <input ref="uploadInput" class="qdt-rb-files__upload" type="file" aria-label="Datei zum Hochladen auswählen" @change="uploadFile" />
          </div>
          <div v-if="transferBusy" class="qdt-rb-files__transfer" role="status" aria-live="polite">
            <q-linear-progress :value="transferProgress" :indeterminate="transferProgress === null" color="primary" aria-label="Dateiübertragung" />
            <span>{{ transferStatus }}</span>
          </div>
          <div v-if="filesError" class="qdt-rb-files__message">{{ filesError }}</div>
          <div v-else-if="filesLoading" class="qdt-rb-loading">
            <q-spinner-dots color="primary" size="48px" />
            <div class="text-subtitle2 q-mt-md text-grey-7">Lade Dateien…</div>
          </div>
          <div v-else-if="!fileEntries.length" class="qdt-rb-files__message">
            Keine Einträge gefunden.
          </div>
          <div
            v-for="entry in fileEntries"
            :key="entry.path || entry.name"
            class="qdt-rb-file-row"
          >
            <Settings v-if="entry.type === 'dir' || entry.is_dir" class="h-4 w-4" />
            <span v-else class="qdt-rb-file-row__file"></span>
            <button type="button" class="qdt-rb-file-row__name" :disabled="transferBusy" @click="entry.type === 'dir' || entry.is_dir ? browseFiles(entry.path) : downloadFile(entry)">
              {{ entry.name || entry.path }}
            </button>
            <span class="qdt-rb-file-row__meta">{{ fileMeta(entry) }}</span>
            <div class="qdt-rb-file-row__actions">
              <UiButton variant="ghost" size="icon" :disabled="transferBusy" :aria-label="`Umbenennen: ${entry.name || entry.path}`" @click.stop="renameEntry(entry)">
                <Pencil class="h-4 w-4" />
              </UiButton>
              <UiButton variant="ghost" size="icon" :disabled="transferBusy" :aria-label="`Löschen: ${entry.name || entry.path}`" @click.stop="deleteEntry(entry)">
                <Trash2 class="h-4 w-4" />
              </UiButton>
            </div>
          </div>
        </div>
      </q-tab-panel>

      <q-tab-panel
        v-if="isWindows"
        name="registry"
        class="q-pa-none"
      >
        <RegistryManager :agent_id="agent_id" />
      </q-tab-panel>
    </q-tab-panels>
  </div>
</template>

<script>
import { ref, computed, onMounted } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useRoute, useRouter } from "vue-router";
import { useQuasar, useMeta } from "quasar";
import {
  abortAgentFileUpload,
  createAgentFolder,
  createAgentFileDownload,
  deleteAgentFile,
  fetchAgent,
  fetchAgentFiles,
  fetchAgentTerminalDefaults,
  finishAgentFileUpload,
  renameAgentFile,
  startAgentFileUpload,
  uploadAgentFileChunk,
} from "@/api/agents";
import { getBaseUrl } from "@/boot/axios";
import { fetchDashboardInfo } from "@/api/core";

import ProcessManager from "@/components/agents/remotebg/ProcessManager.vue";
import ServicesManager from "@/components/agents/remotebg/ServicesManager.vue";
import EventLogManager from "@/components/agents/remotebg/EventLogManager.vue";
import RegistryManager from "@/components/agents/remotebg/RegistryManager.vue";
import registryIcon from "../assets/windows-registry.png";
import TerminalManager from "@/components/agents/remotebg/TerminalManager.vue";
import { ArrowLeft, FolderPlus, Pencil, RefreshCw, Terminal, Settings, Trash2, Upload } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

export default {
  name: "RemoteBackground",
  components: {



    UiButton,


    Settings,
    ArrowLeft,
    FolderPlus,
    Pencil,
    RefreshCw,
    Trash2,
    Upload,

    Terminal,
    ServicesManager,
    EventLogManager,
    ProcessManager,
    RegistryManager,
    TerminalManager,
  
    Tooltip,},
  setup() {
    const $q = useQuasar();
    const { params, query } = useRoute();
    const router = useRouter();

    const tab = ref("terminal");
    const terminalDefaults = ref(null);
    const fileEntries = ref([]);
    const fileParent = ref("");
    const filePath = ref("");
    const filesError = ref("");
    const filesLoading = ref(false);
    const uploadInput = ref(null);
    const transferBusy = ref(false);
    const transferProgress = ref(null);
    const transferStatus = ref("");
    let filesRequest = 0;

    const hostname = ref("");
    const client = ref("");
    const site = ref("");

    const agent_id = computed(() => params.agent_id);
    const platform = computed(() => query.agentPlatform || "");
    const isWindows = computed(() => platform.value === "windows");

    const platformLabel = computed(() => {
      switch (platform.value) {
        case "windows":
          return "Windows";
        case "linux":
          return "Linux";
        case "darwin":
          return "macOS";
        default:
          return platform.value;
      }
    });

    async function getAgentInfo() {
      try {
        const data = await fetchAgent(params.agent_id);
        hostname.value = data.hostname;
        client.value = data.client;
        site.value = data.site_name;
        useMeta({
          title: `${data.hostname} · ${data.client} · ${data.site_name} | Remote Background`,
        });
      } catch (e) {
        console.error(e);
      }
    }

    async function getDashInfo() {
      const { dark_mode } = await fetchDashboardInfo();
      $q.dark.set(dark_mode);
      $q.loadingBar.setDefaults({ size: "0px" });
    }

    function goBack() {
      if (window.history.length > 1) router.back();
      else router.push({ name: "Dashboard" });
    }

    async function browseFiles(path) {
      const request = ++filesRequest;
      filesLoading.value = true;
      filesError.value = "";
      try {
        const data = await fetchAgentFiles(params.agent_id, path || "");
        if (request !== filesRequest) return;
        filePath.value = data.path || "";
        fileParent.value = data.parent || "";
        fileEntries.value = sortFileEntries(data.entries);
      } catch (e) {
        if (request !== filesRequest) return;
        filesError.value =
          e?.response?.data?.detail ||
          e?.response?.data ||
          "Dateiliste konnte nicht geladen werden.";
      } finally {
        if (request === filesRequest) filesLoading.value = false;
      }
    }

    function sortFileEntries(entries) {
      if (!Array.isArray(entries)) return [];
      return [...entries].sort((a, b) => {
        const aDir = a.type === "dir" || a.is_dir === true;
        const bDir = b.type === "dir" || b.is_dir === true;
        if (aDir !== bDir) return aDir ? -1 : 1;
        return String(a.name || a.path || "").localeCompare(
          String(b.name || b.path || ""),
          undefined,
          { sensitivity: "base", numeric: true },
        );
      });
    }

    function fileMeta(entry) {
      if (entry.type === "dir" || entry.is_dir) return "Ordner";
      const size = Number(entry.size);
      if (Number.isFinite(size) && size >= 0) return formatFileSize(size);
      return "Datei";
    }

    function formatFileSize(size) {
      if (size < 1024) return `${size} B`;
      const units = ["KiB", "MiB", "GiB", "TiB"];
      let n = size;
      let unit = -1;
      do {
        n /= 1024;
        unit++;
      } while (n >= 1024 && unit < units.length - 1);
      return `${n.toFixed(1)} ${units[unit]}`;
    }

    function transferError(error, fallback) {
      filesError.value = error?.response?.data?.detail || error?.response?.data || fallback;
    }

    function chooseUpload() {
      uploadInput.value?.click();
    }

    async function runFileMutation(request) {
      if (transferBusy.value) return;
      transferBusy.value = true;
      filesError.value = "";
      try {
        await request();
        await browseFiles(filePath.value);
      } catch (error) {
        transferError(error, "Dateiaktion konnte nicht ausgeführt werden.");
      } finally {
        transferBusy.value = false;
      }
    }

    function newFolder() {
      $q.dialog({
        title: "Neuer Ordner",
        prompt: { model: "", type: "text", label: "Ordnername" },
        cancel: { label: "Abbrechen", flat: true },
        ok: { label: "Erstellen" },
      }).onOk((name) => {
        name = name.trim();
        if (name) runFileMutation(() => createAgentFolder(params.agent_id, filePath.value, name));
      });
    }

    function renameEntry(entry) {
      $q.dialog({
        title: "Eintrag umbenennen",
        prompt: { model: entry.name || "", type: "text", label: "Neuer Name" },
        cancel: { label: "Abbrechen", flat: true },
        ok: { label: "Umbenennen" },
      }).onOk((name) => {
        name = name.trim();
        if (name) runFileMutation(() => renameAgentFile(params.agent_id, entry.path, name));
      });
    }

    function deleteEntry(entry) {
      $q.dialog({
        title: "Eintrag löschen",
        message: `${entry.name || entry.path} dauerhaft löschen? Unterstützt werden nur Dateien und leere Ordner.`,
        cancel: { label: "Abbrechen", flat: true },
        ok: { label: "Löschen", color: "negative" },
      }).onOk(() => runFileMutation(() => deleteAgentFile(params.agent_id, entry.path)));
    }

    async function uploadFile(event) {
      const input = event.target;
      const file = input.files?.[0];
      input.value = "";
      if (!file || transferBusy.value) return;
      transferBusy.value = true;
      transferProgress.value = 0;
      transferStatus.value = `Lade ${file.name} hoch…`;
      filesError.value = "";
      let transferId = "";
      try {
        const transfer = await startAgentFileUpload(params.agent_id, {
          directory: filePath.value,
          name: file.name,
          size: file.size,
        });
        transferId = transfer.transfer_id;
        if (!transferId) throw new Error("Upload transfer was not created");
        const chunkSize = 256 * 1024;
        for (let offset = 0; offset < file.size; offset += chunkSize) {
          await uploadAgentFileChunk(
            params.agent_id,
            transferId,
            offset,
            file.slice(offset, offset + chunkSize),
          );
          transferProgress.value = Math.min((offset + chunkSize) / file.size, 1);
          transferStatus.value = `Lade ${file.name} hoch (${Math.round(transferProgress.value * 100)} %)…`;
        }
        await finishAgentFileUpload(params.agent_id, transferId);
        transferId = "";
        await browseFiles(filePath.value);
      } catch (error) {
        if (transferId) {
          try {
            await abortAgentFileUpload(params.agent_id, transferId);
          } catch (_) {
            // The original transfer error is the useful one.
          }
        }
        transferError(error, "Datei konnte nicht hochgeladen werden.");
      } finally {
        transferBusy.value = false;
        transferProgress.value = null;
        transferStatus.value = "";
      }
    }

    async function downloadFile(entry) {
      if (transferBusy.value) return;
      transferBusy.value = true;
      transferProgress.value = null;
      transferStatus.value = `Bereite ${entry.name || "Datei"} zum Herunterladen vor…`;
      filesError.value = "";
      try {
        const ticket = await createAgentFileDownload(params.agent_id, entry.path);
        const url = new URL(ticket.url.replace(/^\//, ""), `${getBaseUrl()}/`);
        if (url.origin !== window.location.origin) throw new Error("Invalid download URL");
        const link = document.createElement("a");
        link.href = url.href;
        link.download = entry.name || "download";
        document.body.appendChild(link);
        link.click();
        link.remove();
      } catch (error) {
        transferError(error, "Datei konnte nicht heruntergeladen werden.");
      } finally {
        transferBusy.value = false;
        transferProgress.value = null;
        transferStatus.value = "";
      }
    }

    async function getTerminalDefaults() {
      try {
        const data = await fetchAgentTerminalDefaults(params.agent_id);
        terminalDefaults.value = data;

        if (data?.supports_new_terminal !== true) {
          $q.notify({
            type: "warning",
            message:
              "Remote terminal requires agent version 2.11.0 or higher. Please update the agent.",
            timeout: 6000,
          });
        }
      } catch (e) {
        $q.notify({
          type: "negative",
          message:
            e?.response?.data?.detail || "Failed to load terminal settings",
        });
      }
    }

    // vue lifecycle hooks
    onMounted(() => {
      getDashInfo();
      getAgentInfo();
      getTerminalDefaults();
      browseFiles("");
    });

    return {
      tab,
      agent_id,
      registryIcon,
      hostname,
      client,
      site,
      platform,
      platformLabel,
      isWindows,
      fileEntries,
      fileParent,
      filePath,
      filesError,
      filesLoading,
      uploadInput,
      transferBusy,
      transferProgress,
      transferStatus,
      browseFiles,
      chooseUpload,
      uploadFile,
      downloadFile,
      newFolder,
      renameEntry,
      deleteEntry,
      fileMeta,
      goBack,
      terminalDefaults,
    };
  },
};
</script>

<style scoped>
.qdt-rb-root {
  background: #0f1217;
  min-height: 100vh;
  display: flex;
  flex-direction: column;
}

/* === BAR === */
.qdt-rb-bar {
  height: 48px;
  display: flex;
  align-items: center;
  background: linear-gradient(
    90deg,
    #14141d 0%,
    #2a1322 60%,
    #3c1224 100%
  );
  color: #fff;
  padding: 0 0.5rem 0 0.25rem;
  border-bottom: 1px solid rgba(224, 181, 148, 0.18);
  box-shadow: 0 2px 8px rgba(0, 0, 0, 0.25);
  flex: 0 0 auto;
}

.qdt-rb-bar__left {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  flex: 0 0 auto;
  min-width: 0;
}

.qdt-rb-bar__icon {
  color: #e0b594;
  margin-left: 0.25rem;
}

.qdt-rb-bar__id {
  line-height: 1.15;
  margin-left: 0.25rem;
  min-width: 0;
}

.qdt-rb-bar__hostname {
  font-weight: 600;
  font-size: 0.95rem;
  letter-spacing: 0.01em;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.qdt-rb-bar__meta {
  font-size: 0.72rem;
  color: rgba(255, 255, 255, 0.55);
  letter-spacing: 0.04em;
  text-transform: uppercase;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.qdt-rb-bar__platform {
  color: #e0b594;
  font-weight: 500;
}

.qdt-rb-bar__dot {
  margin: 0 0.4rem;
  opacity: 0.5;
}

.qdt-rb-bar__status {
  flex: 1 1 auto;
  display: flex;
  justify-content: center;
}

.qdt-rb-bar__right {
  display: flex;
  align-items: center;
  flex: 0 0 auto;
}

.qdt-rb-pill {
  display: inline-flex;
  align-items: center;
  gap: 0.4rem;
  padding: 0.25rem 0.85rem;
  border-radius: 999px;
  background: rgba(255, 255, 255, 0.06);
  font-size: 0.72rem;
  font-weight: 500;
  letter-spacing: 0.06em;
  text-transform: uppercase;
  color: #e0b594;
  border: 1px solid rgba(224, 181, 148, 0.25);
}

/* === TABS === */
.qdt-rb-tabs {
  background: #fff;
  color: #555;
  border-bottom: 1px solid rgba(0, 0, 0, 0.06);
  box-shadow: 0 1px 3px rgba(0, 0, 0, 0.04);
  flex: 0 0 auto;
}

.qdt-rb-tabs :deep(.q-tab) {
  min-height: 44px;
  font-weight: 500;
  letter-spacing: 0.01em;
  padding: 0 1rem;
}

.qdt-rb-tabs :deep(.q-tab__indicator) {
  height: 2.5px;
  border-radius: 2px 2px 0 0;
}

.qdt-rb-tabs :deep(.q-tab--active) {
  color: #94153e;
}

.qdt-rb-tabs :deep(.q-tab:hover) {
  background: rgba(148, 21, 62, 0.04);
}

body.body--dark .qdt-rb-tabs {
  background: #181821;
  color: rgba(255, 255, 255, 0.7);
  border-bottom-color: rgba(255, 255, 255, 0.06);
}

body.body--dark .qdt-rb-tabs :deep(.q-tab--active) {
  color: #e0b594;
}

body.body--dark .qdt-rb-tabs :deep(.q-tab:hover) {
  background: rgba(224, 181, 148, 0.06);
}

/* === PANELS === */
.qdt-rb-panels {
  background: #0f1217;
  flex: 1 1 auto;
  min-height: 0;
}

.qdt-rb-panels :deep(.q-tab-panel) {
  padding: 0;
}

.qdt-rb-frame {
  width: 100%;
  border: 0;
  display: block;
  background: #0f1217;
}

.qdt-rb-loading {
  position: relative;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  min-height: 60vh;
  color: #9e9e9e;
  background: #fafafa;
}

.qdt-rb-empty-icon {
  color: #64748b;
  height: 36px;
  width: 36px;
}

.qdt-rb-files {
  background: #fafafa;
  color: #1f2933;
  min-height: 60vh;
}

.qdt-rb-files__bar {
  align-items: center;
  border-bottom: 1px solid rgba(15, 18, 23, 0.08);
  display: flex;
  gap: 8px;
  padding: 10px 12px;
}

.qdt-rb-files__path {
  background: #fff;
  border: 1px solid rgba(15, 18, 23, 0.12);
  border-radius: 6px;
  flex: 1 1 auto;
  min-width: 0;
  padding: 8px 10px;
}

.qdt-rb-files__message {
  color: #64748b;
  padding: 28px;
  text-align: center;
}

.qdt-rb-file-row {
  align-items: center;
  background: transparent;
  border: 0;
  border-bottom: 1px solid rgba(15, 18, 23, 0.06);
  color: inherit;
  display: grid;
  gap: 10px;
  grid-template-columns: 18px minmax(0, 1fr) auto auto;
  min-height: 42px;
  padding: 0 14px;
  text-align: left;
  width: 100%;
}

.qdt-rb-files__upload {
  display: none;
}

.qdt-rb-files__transfer {
  display: grid;
  gap: 6px;
  padding: 8px 12px;
}

.qdt-rb-file-row:hover {
  background: rgba(148, 21, 62, 0.04);
}

.qdt-rb-file-row__file {
  background: #94a3b8;
  border-radius: 3px;
  height: 14px;
  width: 12px;
}

.qdt-rb-file-row__name {
  background: transparent;
  border: 0;
  color: inherit;
  cursor: pointer;
  overflow: hidden;
  padding: 10px 0;
  text-align: left;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.qdt-rb-file-row__actions {
  display: flex;
}

.qdt-rb-file-row__meta {
  color: #64748b;
  font-size: 0.8rem;
}

body.body--dark .qdt-rb-loading {
  background: #181821;
}

body.body--dark .qdt-rb-files {
  background: #181821;
  color: rgba(255, 255, 255, 0.82);
}

body.body--dark .qdt-rb-files__path {
  background: #0f1217;
  border-color: rgba(255, 255, 255, 0.12);
  color: rgba(255, 255, 255, 0.86);
}
</style>
