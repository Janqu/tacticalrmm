<template>
  <div class="qdt-tc-root">
    <div class="qdt-tc-bar">
      <!-- LEFT: agent identity -->
      <div class="qdt-tc-bar__left">
        <Tooltip :content="&quot;Zurück zur Übersicht&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="arrow_back" @click="goBack"><ArrowLeft class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
        <Cast class="h-[20px] w-[20px] qdt-tc-bar__icon" />
        <div class="qdt-tc-bar__id">
          <div class="qdt-tc-bar__hostname">
            {{ hostname || "Verbinde…" }}
          </div>
          <div class="qdt-tc-bar__meta">
            <span v-if="client">{{ client }}</span>
            <span v-if="client && site" class="qdt-tc-bar__dot">·</span>
            <span v-if="site">{{ site }}</span>
          </div>
        </div>
      </div>

      <!-- CENTER: status -->
      <div class="qdt-tc-bar__status">
        <div class="qdt-tc-status" :class="`qdt-tc-status--${statusKind}`">
          <span class="qdt-tc-status__dot"></span>
          <span class="qdt-tc-status__label">{{ statusLabel }}</span>
        </div>
      </div>

      <!-- RIGHT: actions -->
      <div class="qdt-tc-bar__right">
        <Tooltip :content="&quot;Mesh-Agent neu starten&quot;">
          <template #trigger>
          <UiButton variant="ghost" class="qdt-tc-btn" @click="restartMeshService"><RefreshCw class="h-4 w-4" />Restart</UiButton>
          </template>
        </Tooltip>
        <Tooltip :content="&quot;Mesh-Agent reparieren (neu installieren)&quot;">
          <template #trigger>
          <UiButton variant="ghost" class="qdt-tc-btn qdt-tc-btn--danger" @click="repairMeshCentral"><Sparkles class="h-4 w-4" />Recover</UiButton>
          </template>
        </Tooltip>
        <q-separator
          vertical
          dark
          class="q-mx-sm"
          style="opacity: 0.25"
        />
        <Tooltip :content="&quot;In neuem Tab öffnen&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="open_in_new" @click="openInNewTab" :disable="!control"><ExternalLink class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </div>
    </div>

    <div
      class="qdt-tc-frame"
      :style="{ height: `${$q.screen.height - 48}px` }"
    >
      <iframe
        v-show="control"
        :src="control"
        allow="clipboard-read; clipboard-write"
        allowfullscreen
        frameborder="0"
      ></iframe>
      <div v-if="!control" class="qdt-tc-loading">
        <q-spinner-dots color="primary" size="64px" />
        <div class="text-subtitle1 q-mt-md text-grey-7">
          Verbinde mit Mesh-Agent…
        </div>
      </div>
    </div>
  </div>
</template>

<script>
import { ref, computed, onMounted } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useRoute, useRouter } from "vue-router";
import { useMeta, useQuasar } from "quasar";
import { fetchAgentMeshCentralURLs, sendAgentRecoverMesh } from "@/api/agents";
import { fetchDashboardInfo } from "@/api/core";
import { sendAgentServiceAction } from "@/api/services";
import { notifySuccess } from "@/utils/notify";
import { useConfigStore } from "@/stores";
import { Cast } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

export default {
  components: {

 UiButton,
 Cast, Tooltip },
  name: "TakeControl",
  setup() {
    const $q = useQuasar();
    const { params } = useRoute();
    const router = useRouter();

    const control = ref("");
    const status = ref(null);
    const hostname = ref("");
    const client = ref("");
    const site = ref("");

    const statusKind = computed(() => {
      switch (status.value) {
        case "online":
          return "online";
        case "offline":
          return "offline";
        default:
          return "unknown";
      }
    });

    const statusLabel = computed(() => {
      switch (status.value) {
        case "online":
          return "Online";
        case "offline":
          return "Offline";
        default:
          return "Unbekannt";
      }
    });

    onMounted(() => {
      useConfigStore().getDashInfo(false);
      getDashInfo();
      getMeshURLs();
    });

    async function getMeshURLs() {
      $q.loading.show();
      try {
        const data = await fetchAgentMeshCentralURLs(params.agent_id);
        control.value = data.control;
        status.value = data.status;
        hostname.value = data.hostname;
        client.value = data.client;
        site.value = data.site;
        useMeta({
          title: `${data.hostname} · ${data.client} · ${data.site} | Take Control`,
        });
      } catch (e) {
        console.error(e);
      }
      $q.loading.hide();
    }

    async function getDashInfo() {
      const { dark_mode, loading_bar_color } = await fetchDashboardInfo();
      $q.dark.set(dark_mode);
      $q.loadingBar.setDefaults({ color: loading_bar_color });
    }

    async function repairMeshCentral() {
      control.value = "";
      $q.loading.show({ message: "Repariere Mesh-Agent…" });
      try {
        const data = await sendAgentRecoverMesh(params.agent_id);
        await getMeshURLs();
        setTimeout(() => notifySuccess(data), 500);
      } catch (e) {
        console.error(e);
      }
      $q.loading.hide();
    }

    async function restartMeshService() {
      $q.loading.show({ message: "Starte Mesh-Agent neu…" });
      try {
        await sendAgentServiceAction(params.agent_id, "mesh agent", {
          sv_action: "restart",
        });
        setTimeout(
          () => notifySuccess("Mesh-Agent-Service wurde neu gestartet"),
          500,
        );
      } catch (e) {
        console.error(e);
      }
      $q.loading.hide();
    }

    function openInNewTab() {
      if (control.value) window.open(control.value, "_blank", "noopener");
    }

    function goBack() {
      if (window.history.length > 1) router.back();
      else router.push({ name: "Dashboard" });
    }

    return {
      control,
      status,
      hostname,
      client,
      site,
      statusKind,
      statusLabel,
      repairMeshCentral,
      restartMeshService,
      openInNewTab,
      goBack,
    };
  },
};
</script>

<style scoped>
.qdt-tc-root {
  background: #0f1217;
  min-height: 100vh;
}

/* === BAR === */
.qdt-tc-bar {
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
}

.qdt-tc-bar__left {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  flex: 0 0 auto;
  min-width: 0;
}

.qdt-tc-bar__icon {
  color: #e0b594;
  margin-left: 0.25rem;
}

.qdt-tc-bar__id {
  line-height: 1.15;
  margin-left: 0.25rem;
  min-width: 0;
}

.qdt-tc-bar__hostname {
  font-weight: 600;
  font-size: 0.95rem;
  letter-spacing: 0.01em;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.qdt-tc-bar__meta {
  font-size: 0.72rem;
  color: rgba(255, 255, 255, 0.55);
  letter-spacing: 0.04em;
  text-transform: uppercase;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.qdt-tc-bar__dot {
  margin: 0 0.4rem;
  opacity: 0.5;
}

.qdt-tc-bar__status {
  flex: 1 1 auto;
  display: flex;
  justify-content: center;
}

.qdt-tc-bar__right {
  display: flex;
  align-items: center;
  gap: 0.25rem;
  flex: 0 0 auto;
}

/* === STATUS PILL === */
.qdt-tc-status {
  display: inline-flex;
  align-items: center;
  gap: 0.5rem;
  padding: 0.25rem 0.85rem;
  border-radius: 999px;
  background: rgba(255, 255, 255, 0.06);
  font-size: 0.78rem;
  font-weight: 500;
  letter-spacing: 0.04em;
  text-transform: uppercase;
  border: 1px solid rgba(255, 255, 255, 0.08);
}

.qdt-tc-status__dot {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: #888;
  box-shadow: 0 0 0 0 currentColor;
  animation: qdt-tc-pulse 2s infinite;
}

.qdt-tc-status--online {
  color: #6fd99b;
  border-color: rgba(111, 217, 155, 0.35);
  background: rgba(111, 217, 155, 0.08);
}

.qdt-tc-status--online .qdt-tc-status__dot {
  background: #6fd99b;
  color: rgba(111, 217, 155, 0.55);
}

.qdt-tc-status--offline {
  color: #ffb674;
  border-color: rgba(255, 182, 116, 0.35);
  background: rgba(255, 182, 116, 0.08);
}

.qdt-tc-status--offline .qdt-tc-status__dot {
  background: #ffb674;
  color: rgba(255, 182, 116, 0.55);
}

.qdt-tc-status--unknown {
  color: #ff7a99;
  border-color: rgba(255, 122, 153, 0.35);
  background: rgba(255, 122, 153, 0.08);
}

.qdt-tc-status--unknown .qdt-tc-status__dot {
  background: #ff7a99;
  color: rgba(255, 122, 153, 0.55);
}

@keyframes qdt-tc-pulse {
  0% {
    box-shadow: 0 0 0 0 currentColor;
  }
  70% {
    box-shadow: 0 0 0 6px transparent;
  }
  100% {
    box-shadow: 0 0 0 0 transparent;
  }
}

/* === BUTTONS === */
.qdt-tc-btn {
  border-radius: 6px;
  padding: 0 0.6rem;
  font-weight: 500;
  letter-spacing: 0.01em;
}

.qdt-tc-btn :deep(.q-btn__content) {
  gap: 0.25rem;
}

.qdt-tc-btn:hover {
  background: rgba(255, 255, 255, 0.08) !important;
}

.qdt-tc-btn--danger:hover {
  background: rgba(201, 42, 79, 0.18) !important;
}

/* === IFRAME WRAPPER === */
.qdt-tc-frame {
  position: relative;
  width: 100%;
  background: #0f1217;
}

.qdt-tc-frame iframe {
  width: 100%;
  height: 100%;
  border: 0;
  display: block;
}

.qdt-tc-loading {
  position: absolute;
  inset: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  color: #9e9e9e;
}
</style>
