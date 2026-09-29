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

      <div class="qdt-rb-bar__right">
        <Tooltip :content="&quot;Aktuelles Panel in neuem Tab öffnen&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="open_in_new" @click="openCurrentTabExternal" :disable="!externalUrlAvailable"><ExternalLink class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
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
          v-if="terminalMode === 'new'"
          :agent_id="agent_id"
          :agentPlatform="$route.query.agentPlatform"
          :terminalDefaults="terminalDefaults"
        />
        <template v-else>
          <div v-if="!terminal" class="qdt-rb-loading">
            <q-spinner-dots color="primary" size="48px" />
            <div class="text-subtitle2 q-mt-md text-grey-7">
              Verbinde Terminal…
            </div>
          </div>
          <iframe
            v-show="terminal"
            allow="clipboard-read; clipboard-write"
            :src="terminal"
            class="qdt-rb-frame"
            :style="frameStyle"
          ></iframe>
        </template>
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
        <div v-if="!file" class="qdt-rb-loading">
          <q-spinner-dots color="primary" size="48px" />
          <div class="text-subtitle2 q-mt-md text-grey-7">
            Verbinde File Browser…
          </div>
        </div>
        <iframe
          v-show="file"
          allow="clipboard-read; clipboard-write"
          :src="file"
          class="qdt-rb-frame"
          :style="frameStyle"
        ></iframe>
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
  fetchAgentMeshCentralURLs,
  fetchAgentTerminalDefaults,
} from "@/api/agents";
import { fetchDashboardInfo } from "@/api/core";

import ProcessManager from "@/components/agents/remotebg/ProcessManager.vue";
import ServicesManager from "@/components/agents/remotebg/ServicesManager.vue";
import EventLogManager from "@/components/agents/remotebg/EventLogManager.vue";
import RegistryManager from "@/components/agents/remotebg/RegistryManager.vue";
import registryIcon from "../assets/windows-registry.png";
import TerminalManager from "@/components/agents/remotebg/TerminalManager.vue";
import { Terminal, Settings } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

export default {
  name: "RemoteBackground",
  components: {



    UiButton,


    Settings,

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

    const terminal = ref("");
    const file = ref("");
    const tab = ref("terminal");
    const terminalMode = ref("legacy");
    const terminalDefaults = ref(null);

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

    const externalUrlAvailable = computed(() => {
      if (tab.value === "terminal") return !!terminal.value;
      if (tab.value === "filebrowser") return !!file.value;
      return false;
    });

    const frameStyle = computed(() => ({
      height: `${$q.screen.height - 112}px`,
      width: "100%",
      border: "0",
      display: "block",
    }));

    async function getMeshURLs() {
      const data = await fetchAgentMeshCentralURLs(params.agent_id);
      terminal.value = data.terminal;
      file.value = data.file;
      hostname.value = data.hostname;
      client.value = data.client;
      site.value = data.site;
      useMeta({
        title: `${data.hostname} · ${data.client} · ${data.site} | Remote Background`,
      });
    }

    async function getDashInfo() {
      const { dark_mode } = await fetchDashboardInfo();
      $q.dark.set(dark_mode);
      $q.loadingBar.setDefaults({ size: "0px" });
    }

    function openCurrentTabExternal() {
      const url = tab.value === "terminal" ? terminal.value : file.value;
      if (url) window.open(url, "_blank", "noopener");
    }

    function goBack() {
      if (window.history.length > 1) router.back();
      else router.push({ name: "Dashboard" });
    }

    async function getTerminalDefaults() {
      try {
        const data = await fetchAgentTerminalDefaults(params.agent_id);
        terminalDefaults.value = data;

        // TODO remove this after a few releases as all agents should be updated by then
        const wantsNewTerminal = data?.terminal_mode === "new";
        const supportsNewTerminal = data?.supports_new_terminal === true;

        if (wantsNewTerminal && !supportsNewTerminal) {
          terminalMode.value = "legacy";

          $q.notify({
            type: "warning",
            message:
              "New terminal mode requires agent version 2.11.0 or higher. Reverting to legacy terminal mode. Please update the agent to use the new terminal.",
            timeout: 6000,
          });
          return;
        }

        terminalMode.value = wantsNewTerminal ? "new" : "legacy";
      } catch (e) {
        terminalMode.value = "legacy";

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
      getMeshURLs();
      getTerminalDefaults();
    });

    return {
      terminal,
      file,
      tab,
      agent_id,
      registryIcon,
      hostname,
      client,
      site,
      platform,
      platformLabel,
      isWindows,
      externalUrlAvailable,
      frameStyle,
      openCurrentTabExternal,
      goBack,
      terminalMode,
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

body.body--dark .qdt-rb-loading {
  background: #181821;
}
</style>
