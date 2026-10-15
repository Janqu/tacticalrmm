<template>
  <q-list dense style="min-width: 200px">
    <!-- edit agent -->
    <q-item clickable v-close-popup @click="showEditAgent(agent.agent_id)">
      <q-item-section side>
        <Pencil class="h-3 w-3" />
      </q-item-section>
      <q-item-section>Edit {{ agent.hostname }}</q-item-section>
    </q-item>
    <!-- agent pending actions -->
    <q-item clickable v-close-popup @click="showPendingActionsModal(agent)">
      <q-item-section side>
        <Clock class="h-3 w-3" />
      </q-item-section>
      <q-item-section>Pending Agent Actions</q-item-section>
    </q-item>
    <!-- take control -->
    <q-item
      clickable
      v-ripple
      v-close-popup
      @click="runTakeControl(agent.agent_id)"
    >
      <q-item-section side>
        <Monitor class="h-3 w-3" />
      </q-item-section>

      <q-item-section>Take Control</q-item-section>
    </q-item>

    <!-- vnc -->
    <q-item
      clickable
      v-ripple
      v-close-popup
      @click="launchWebVNC(agent.agent_id)"
    >
      <q-item-section side>
        <ScreenShare class="h-3 w-3" />
      </q-item-section>

      <q-item-section>VNC</q-item-section>
    </q-item>

    <q-item clickable v-ripple :disable="urlActions.length === 0">
      <q-item-section side>
        <ExternalLink class="h-3 w-3" />
      </q-item-section>
      <q-item-section>Run URL Action</q-item-section>
      <q-item-section side>
        <ChevronRight />
      </q-item-section>
      <q-menu auto-close anchor="top end" self="top start">
        <q-list>
          <q-item
            v-for="action in urlActions"
            :key="action.id"
            dense
            clickable
            v-close-popup
            @click="
              runURLAction({ agent_id: agent.agent_id, action: action.id })
            "
          >
            <q-item-section>{{ action.name }}</q-item-section>
          </q-item>
        </q-list>
      </q-menu>
    </q-item>

    <q-item clickable v-ripple v-close-popup @click="showSendCommand(agent)">
      <q-item-section side>
        <Terminal class="h-3 w-3" />
      </q-item-section>
      <q-item-section>Send Command</q-item-section>
    </q-item>

    <q-item clickable v-ripple v-close-popup @click="showRunScript(agent)">
      <q-item-section side>
        <Terminal class="h-3 w-3" />
      </q-item-section>
      <q-item-section>Run Script</q-item-section>
    </q-item>

    <q-item clickable v-ripple :disable="favoriteScripts.length === 0">
      <q-item-section side>
        <Star class="h-3 w-3" />
      </q-item-section>
      <q-item-section>Run Favorited Script</q-item-section>
      <q-item-section side>
        <ChevronRight />
      </q-item-section>
      <q-menu auto-close anchor="top end" self="top start">
        <q-list>
          <q-item
            v-for="script in favoriteScripts"
            :key="script.value"
            dense
            clickable
            v-close-popup
            @click="showRunScript(agent, script.value)"
          >
            <q-item-section>{{ script.label }}</q-item-section>
          </q-item>
        </q-list>
      </q-menu>
    </q-item>

    <q-item
      clickable
      v-close-popup
      @click="runRemoteBackground(agent.agent_id, agent.plat)"
    >
      <q-item-section side>
        <Terminal class="h-3 w-3" />
      </q-item-section>
      <q-item-section>Remote Background</q-item-section>
    </q-item>

    <!-- maintenance mode -->
    <q-item clickable v-close-popup @click="toggleMaintenance(agent)">
      <q-item-section side>
        <Construction class="h-3 w-3" />
      </q-item-section>
      <q-item-section>
        {{
          agent.maintenance_mode
            ? "Disable Maintenance Mode"
            : "Enable Maintenance Mode"
        }}
      </q-item-section>
    </q-item>

    <!-- patch management -->
    <q-item clickable>
      <q-item-section side>
        <RefreshCw class="h-3 w-3" />
      </q-item-section>
      <q-item-section>Patch Management</q-item-section>
      <q-item-section side>
        <ChevronRight />
      </q-item-section>

      <q-menu auto-close anchor="top right" self="top left">
        <q-list dense style="min-width: 100px">
          <q-item clickable v-ripple @click="runPatchStatusScan(agent)">
            <q-item-section>Run Patch Status Scan</q-item-section>
          </q-item>
          <q-item clickable v-ripple @click="installPatches(agent)">
            <q-item-section>Install Patches Now</q-item-section>
          </q-item>
        </q-list>
      </q-menu>
    </q-item>

    <q-item clickable v-close-popup @click="runChecks(agent)">
      <q-item-section side>
        <CheckCheck class="h-3 w-3" />
      </q-item-section>
      <q-item-section>Run Checks</q-item-section>
    </q-item>

    <q-item clickable v-close-popup @click="wakeUp(agent)">
      <q-item-section side>
        <ZapOff class="h-3 w-3" />
      </q-item-section>
      <q-item-section>Wake-Up (WoL)</q-item-section>
    </q-item>

    <q-item clickable>
      <q-item-section side>
        <Power class="h-3 w-3" />
      </q-item-section>
      <q-item-section>Reboot</q-item-section>
      <q-item-section side>
        <ChevronRight />
      </q-item-section>

      <q-menu auto-close anchor="top right" self="top left">
        <q-list dense style="min-width: 100px">
          <!-- reboot now -->
          <q-item clickable v-ripple @click="rebootNow(agent)">
            <q-item-section>Now</q-item-section>
          </q-item>
          <!-- reboot later -->
          <q-item clickable v-ripple @click="showRebootLaterModal(agent)">
            <q-item-section>Later</q-item-section>
          </q-item>
        </q-list>
      </q-menu>
    </q-item>

    <q-item clickable v-close-popup @click="shutdown(agent)">
      <q-item-section side>
        <Power class="h-3 w-3" />
      </q-item-section>
      <q-item-section>Shutdown</q-item-section>
    </q-item>

    <q-item clickable v-close-popup @click="showPolicyAdd(agent)">
      <q-item-section side>
        <FileLock class="h-3 w-3" />
      </q-item-section>
      <q-item-section>Assign Automation Policy</q-item-section>
    </q-item>

    <q-item
      clickable
      v-if="
        $integrations &&
        $integrations.agentMenuIntegrations &&
        $integrations.agentMenuIntegrations.length > 0
      "
    >
      <q-item-section side>
        <BarChart3 class="h-3 w-3" />
      </q-item-section>
      <q-item-section>Reporting</q-item-section>
      <q-item-section side>
        <ChevronRight />
      </q-item-section>
      <integrations-context-menu type="agent" :id="agent.agent_id" />
    </q-item>

    <q-item clickable v-close-popup @click="showAgentRecovery(agent)">
      <q-item-section side>
        <Cross class="h-3 w-3" />
      </q-item-section>
      <q-item-section>Go-Agent neu starten</q-item-section>
    </q-item>

    <q-item clickable v-close-popup @click="pingAgent(agent)">
      <q-item-section side>
        <Trash2 class="h-3 w-3" />
      </q-item-section>
      <q-item-section>Go-Agent deinstallieren</q-item-section>
    </q-item>

    <Separator />
    <q-item clickable v-close-popup>
      <q-item-section>Close</q-item-section>
    </q-item>
  </q-list>
</template>

<script>
// composition imports
import { ref, inject, onMounted } from "vue";
import { useQuasar } from "quasar";
import { fetchURLActions, runURLAction } from "@/api/core";
import {
  editAgent,
  agentRebootNow,
  agentShutdown,
  sendAgentPing,
  removeAgent,
  runRemoteBackground,
  runTakeControl,
  runWebVNC,
  wakeUpWOL,
} from "@/api/agents";
import { runAgentUpdateScan, runAgentUpdateInstall } from "@/api/winupdates";
import { runAgentChecks } from "@/api/checks";
import { fetchScripts } from "@/api/scripts";
import { notifySuccess, notifyError } from "@/utils/notify";

// ui imports
import PendingActions from "@/components/logs/PendingActions.vue";
import AgentRecovery from "@/components/modals/agents/AgentRecovery.vue";
import PolicyAdd from "@/components/automation/modals/PolicyAdd.vue";
import RebootLater from "@/components/modals/agents/RebootLater.vue";
import EditAgent from "@/components/modals/agents/EditAgent.vue";
import SendCommand from "@/components/modals/agents/SendCommand.vue";
import RunScript from "@/components/modals/agents/RunScript.vue";
import IntegrationsContextMenu from "@/components/ui/IntegrationsContextMenu.vue";
import ConfirmYesDialog from "@/components/agents/ConfirmYesDialog.vue";
import { openDialog } from "@/composables/dialog";
import { useConfigStore, useAgentsStore } from "@/stores";
import Separator from "@/components/ui/Separator.vue";
import { Pencil, Clock, Monitor, ScreenShare, ExternalLink, ChevronRight, Terminal, Star, Construction, RefreshCw, CheckCheck, ZapOff, Power, FileLock, BarChart3, Cross, Trash2 } from "lucide-vue-next";

export default {
  name: "AgentActionMenu",
  components: {


















    Trash2,

















    Cross,
















    BarChart3,















    FileLock,














    Power,













    ZapOff,












    CheckCheck,











    RefreshCw,










    Construction,









    Star,








    Terminal,







    ChevronRight,






    ExternalLink,





    ScreenShare,




    Monitor,



    Clock,


    Pencil,

    Separator,
    IntegrationsContextMenu,
  },
  props: {
    agent: !Object,
  },
  setup() {
    // setup quasar
    const $q = useQuasar();

    // setup vuex
    const refreshDashboard = inject("refreshDashboard");

    const urlActions = ref([]);
    const favoriteScripts = ref([]);

    function showEditAgent(agent_id) {
      $q.dialog({
        component: EditAgent,
        componentProps: {
          agent_id: agent_id,
        },
      }).onOk(refreshDashboard);
    }

    function showPendingActionsModal(agent) {
      $q.dialog({
        component: PendingActions,
        componentProps: {
          agent: agent,
        },
      });
    }

    async function getURLActions() {
      try {
        urlActions.value = (await fetchURLActions())
          .filter((action) => action.action_type === "web")
          .sort((a, b) => a.name.localeCompare(b.name));
      } catch (e) {
        console.error(e);
      }
    }

    function showSendCommand(agent) {
      $q.dialog({
        component: SendCommand,
        componentProps: {
          agent: agent,
        },
      });
    }

    function showRunScript(agent, script = undefined) {
      $q.dialog({
        component: RunScript,
        componentProps: {
          agent,
          script,
        },
      });
    }

    async function getFavoriteScripts() {
      favoriteScripts.value = [];

      try {
        const data = await fetchScripts({
          showCommunityScripts: useConfigStore().showCommunityScripts,
        });

        const scripts = data.filter((script) => !!script.favorite);

        favoriteScripts.value = scripts
          .map((script) => ({
            label: script.name,
            value: script.id,
            timeout: script.default_timeout,
            args: script.args,
          }))
          .sort((a, b) => a.label.localeCompare(b.label));
      } catch (e) {
        console.error(e);
      }
    }

    async function toggleMaintenance(agent) {
      let data = {
        maintenance_mode: !agent.maintenance_mode,
      };

      try {
        await editAgent(agent.agent_id, data);
        notifySuccess(
          `Maintenance mode was ${
            agent.maintenance_mode ? "disabled" : "enabled"
          } on ${agent.hostname}`,
        );
        useAgentsStore().refreshSummaryTab = true;
        refreshDashboard();
      } catch (e) {
        console.error(e);
      }
    }

    async function runPatchStatusScan(agent) {
      try {
        await runAgentUpdateScan(agent.agent_id);
        notifySuccess(`Scan will be run shortly on ${agent.hostname}`);
      } catch (e) {
        console.error(e);
      }
    }

    async function installPatches(agent) {
      try {
        const data = await runAgentUpdateInstall(agent.agent_id);
        notifySuccess(data);
      } catch (e) {
        console.error(e);
      }
    }

    async function runChecks(agent) {
      try {
        const data = await runAgentChecks(agent.agent_id);
        notifySuccess(data);
      } catch (e) {
        console.error(e);
      }
    }

    async function wakeUp(agent) {
      try {
        const data = await wakeUpWOL(agent.agent_id);
        notifySuccess(data);
      } catch (e) {
        notifyError(wolFailureMessage(e), 6000);
      }
    }

    function wolFailureMessage(error) {
      const detail = error?.response?.data?.detail || error?.response?.data;
      if (typeof detail !== "string")
        return "Wake-on-LAN konnte nicht gesendet werden.";
      if (detail.includes("MAC address") || detail.includes("IPv4 subnet"))
        return "Netzwerkinventar fehlt oder ist veraltet. Inventar aktualisieren und erneut versuchen.";
      if (detail.includes("online relay agent"))
        return "Kein geeigneter Online-Agent am selben Standort verfügbar.";
      if (detail.includes("not confirmed by a relay agent"))
        return "Online-Agents wurden kontaktiert, der Versand aber nicht bestätigt.";
      return "Wake-on-LAN konnte nicht gesendet werden.";
    }

    function showRebootLaterModal(agent) {
      $q.dialog({
        component: RebootLater,
        componentProps: {
          agent: agent,
        },
      }).onOk(refreshDashboard);
    }

    function launchWebVNC(agent_id) {
      $q.dialog({
        title: "VNC Server Port",
        message: "Enter the VNC server port:",
        prompt: {
          model: "5900",
          type: "text",
        },
        cancel: true,
        ok: { label: "Launch", color: "primary" },
        persistent: true,
      }).onOk((port) => {
        runWebVNC(agent_id, port);
      });
    }

    function rebootNow(agent) {
      $q.dialog({
        title: "Are you sure?",
        message: `Reboot ${agent.hostname} now`,
        cancel: true,
        persistent: true,
      }).onOk(async () => {
        $q.loading.show();
        try {
          await agentRebootNow(agent.agent_id);
          notifySuccess(`${agent.hostname} will now be restarted`);
          $q.loading.hide();
        } catch (e) {
          $q.loading.hide();
          console.error(e);
        }
      });
    }

    function shutdown(agent) {
      openDialog(ConfirmYesDialog, {
        persistent: true,
        componentProps: {
          hostname: agent.hostname,
          actionVerb: "shutdown",
          title: "Confirm Shutdown",
          okLabel: "Shutdown",
          okColor: "negative",
        },
      }).onOk(async () => {
        $q.loading.show();
        try {
          await agentShutdown(agent.agent_id);
          notifySuccess(`${agent.hostname} will now be shutdown`);
          $q.loading.hide();
        } catch (e) {
          $q.loading.hide();
          console.error(e);
        }
      });
    }

    function showPolicyAdd(agent) {
      $q.dialog({
        component: PolicyAdd,
        componentProps: {
          type: "agent",
          object: agent,
        },
      }).onOk(refreshDashboard);
    }

    function showAgentRecovery(agent) {
      $q.dialog({
        component: AgentRecovery,
        componentProps: {
          agent: agent,
        },
      });
    }

    async function pingAgent(agent) {
      try {
        $q.loading.show();
        const data = await sendAgentPing(agent.agent_id);
        $q.loading.hide();
        if (data.status === "offline") {
          $q.dialog({
            title: "Go-Agent ist offline",
            message: `${agent.hostname} ist nicht erreichbar. Beim Entfernen wird nur der RMM-Datensatz gelöscht. Der Go-Agent bleibt auf dem Gerät installiert, wird nicht mehr verwaltet und muss manuell deinstalliert werden.`,
            cancel: { label: "Abbrechen", flat: true },
            ok: { label: "Nur RMM-Datensatz entfernen", color: "negative" },
            persistent: true,
          }).onOk(() => deleteAgent(agent, true));
        } else if (data.status === "online") {
          deleteAgent(agent);
        } else {
          notifyError("Something went wrong");
        }
      } catch (e) {
        $q.loading.hide();
        console.error(e);
      }
    }

    function deleteAgent(agent, force = false) {
      openDialog(ConfirmYesDialog, {
        persistent: true,
        componentProps: {
          hostname: agent.hostname,
          actionVerb: force
            ? "forced removal of the RMM record only; the Go-Agent remains installed and unmanaged"
            : "uninstallation of the native Go-Agent",
          title: force
            ? "Nur RMM-Datensatz entfernen"
            : "Go-Agent deinstallieren",
          okLabel: force ? "RMM-Datensatz entfernen" : "Deinstallieren",
          okColor: "negative",
        },
      }).onOk(async () => {
        try {
          const data = await removeAgent(agent.agent_id, force);
          notifySuccess(data);
          refreshDashboard(
            false /* clearTreeSelected */,
            true /* clearSubTable */,
          );
        } catch (e) {
          console.error(e);
        }
      });
    }

    onMounted(async () => {
      await getURLActions();
      await getFavoriteScripts();
    });

    return {
      // reactive data
      urlActions,
      favoriteScripts,

      // methods
      showEditAgent,
      showPendingActionsModal,
      runTakeControl,
      runRemoteBackground,
      getURLActions,
      runURLAction,
      showSendCommand,
      showRunScript,
      getFavoriteScripts,
      toggleMaintenance,
      runPatchStatusScan,
      installPatches,
      runChecks,
      showRebootLaterModal,
      rebootNow,
      shutdown,
      showPolicyAdd,
      showAgentRecovery,
      pingAgent,
      wakeUp,
      launchWebVNC,
    };
  },
};
</script>
