<template>
  <div class="pb-2">
    <div class="flex items-center gap-2 px-4 py-2 min-h-10 text-sm qdt-filebar">
      <q-btn-group flat>
        <UiButton variant="ghost"><q-menu>
            <q-list dense style="min-width: 100px">
              <q-item clickable>
                <q-item-section>Add</q-item-section>
                <q-item-section side>
                  <ChevronRight />
                </q-item-section>
                <q-menu anchor="top right" self="top left">
                  <q-list dense style="min-width: 100px">
                    <q-item clickable v-close-popup @click="showAddClientModal">
                      <q-item-section>Client</q-item-section>
                    </q-item>
                    <q-item clickable v-close-popup @click="showAddSiteModal">
                      <q-item-section>Site</q-item-section>
                    </q-item>
                  </q-list>
                </q-menu>
              </q-item>

              <q-item clickable v-close-popup @click="showAuditManager">
                <q-item-section>Audit Log</q-item-section>
              </q-item>
              <q-item clickable v-close-popup @click="showDebugLog">
                <q-item-section>Debug Log</q-item-section>
              </q-item>
            </q-list>
          </q-menu></UiButton>
                     
        <UiButton variant="ghost"><q-menu auto-close>
            <q-list dense style="min-width: 100px">
              <q-item clickable v-close-popup @click="showPendingActions">
                <q-item-section>Pending Actions</q-item-section>
              </q-item>
            </q-list>
          </q-menu></UiButton>
                       
        <UiButton variant="ghost"><q-menu auto-close>
            <q-list dense style="min-width: 100px">
              <q-item clickable v-close-popup @click="showInstallAgent = true">
                <q-item-section>Install Agent</q-item-section>
              </q-item>
              <q-item clickable v-close-popup @click="showDeployments">
                <q-item-section>Manage Deployments</q-item-section>
              </q-item>
              <q-item
                clickable
                v-close-popup
                @click="showUpdateAgentsModal = true"
              >
                <q-item-section>Update Agents</q-item-section>
              </q-item>
            </q-list>
          </q-menu></UiButton>

                         
        <UiButton variant="ghost"><q-menu auto-close>
            <q-list dense style="min-width: 100px">
                                      
              <q-item clickable v-close-popup @click="showClientsManager">
                <q-item-section>Clients Manager</q-item-section>
              </q-item>
                                     
              <q-item clickable v-close-popup @click="showScriptManager">
                <q-item-section>Script Manager</q-item-section>
              </q-item>
                                         
              <q-item clickable v-close-popup @click="showAutomationManager">
                <q-item-section>Automation Manager</q-item-section>
              </q-item>
                                     
              <q-item clickable v-close-popup @click="showAlertsManager">
                <q-item-section>Alerts Manager</q-item-section>
              </q-item>
                                          
              <q-item clickable v-close-popup @click="showPermissionsManager">
                <q-item-section>Permissions Manager</q-item-section>
              </q-item>
                                    
              <q-item clickable v-close-popup @click="showAdminManager = true">
                <q-item-section>User Administration</q-item-section>
              </q-item>
                                    
              <q-item
                clickable
                v-close-popup
                @click="showEditCoreSettingsModal = true"
              >
                <q-item-section>Global Settings</q-item-section>
              </q-item>

              <q-item clickable v-close-popup @click="showBackupOverview">
                <q-item-section>Backup Übersicht</q-item-section>
              </q-item>
              <q-item clickable v-close-popup @click="showBackupStorage">
                <q-item-section>Backup Speicher</q-item-section>
              </q-item>
              <q-item clickable v-close-popup @click="showMatrixChannels">
                <q-item-section>Matrix-Kanäle</q-item-section>
              </q-item>
                                
              <q-item
                v-if="!hosted"
                clickable
                v-close-popup
                @click="showCodeSign = true"
              >
                <q-item-section>Code Signing</q-item-section>
              </q-item>
            </q-list>
          </q-menu></UiButton>
                      
        <UiButton variant="ghost"><q-menu auto-close>
            <q-list dense style="min-width: 100px">
                                   
              <q-item
                clickable
                v-close-popup
                @click="showBulkAction('command')"
              >
                <q-item-section>Bulk Command</q-item-section>
              </q-item>
                                  
              <q-item clickable v-close-popup @click="showBulkAction('script')">
                <q-item-section>Bulk Script</q-item-section>
              </q-item>
                                            
              <q-item clickable v-close-popup @click="showBulkAction('patch')">
                <q-item-section>Bulk Patch Management</q-item-section>
              </q-item>

              <q-item clickable v-close-popup @click="showBulkAction('usb')">
                <q-item-section>Bulk USB-Steuerung</q-item-section>
              </q-item>
                                         
              <q-item
                clickable
                v-close-popup
                @click="showServerMaintenance = true"
              >
                <q-item-section>Server Maintenance</q-item-section>
              </q-item>
                                  
              <q-item clickable v-close-popup @click="clearCache">
                <q-item-section>Clear Cache</q-item-section>
              </q-item>
                                          
              <q-item clickable v-close-popup @click="bulkRecoverAgents">
                <q-item-section>Alle Go-Agents neu starten</q-item-section>
              </q-item>
                                   
            </q-list>
          </q-menu></UiButton>
                             
        <UiButton variant="ghost"><q-menu auto-close>
            <q-list
              v-if="
                $integrations &&
                $integrations.fileBarIntegrations &&
                $integrations.fileBarIntegrations.length > 0
              "
              dense
              style="min-width: 100px"
            >
              <q-item
                v-for="integration in $integrations.fileBarIntegrations"
                :key="integration.name"
                @click="
                  integration.type === 'dialog'
                    ? $q.dialog({ component: integration.component })
                    : undefined
                "
                :to="integration.type === 'route' ? integration.uri : undefined"
                clickable
                v-close-popup
              >
                <q-item-section>{{ integration.name }}</q-item-section>
              </q-item>
            </q-list>
            <q-list v-else dense style="min-width: 100px">
              <q-item
                clickable
                v-close-popup
                @click="
                  notifyWarning(
                    'Reporting feature requires a Tier 2 or higher sponsorship. Please check the docs for more info.',
                    10000,
                  )
                "
              >
                <q-item-section>Reporting Manager</q-item-section>
              </q-item>
            </q-list>
          </q-menu></UiButton>
                                                                  
        <UiButton variant="ghost" @click="showQdtReports">QDT Reports</UiButton>
        <UiButton variant="ghost" @click="showReportArchive">Berichtsarchiv</UiButton>
                                                                               
        <UiButton variant="ghost" @click="showSnmpDevices">SNMP-Geräte</UiButton>
        <UiButton variant="ghost" @click="showMobileDevices">Mobile Geräte</UiButton>
                     
        <UiButton variant="ghost" v-if="!hosted"><q-menu auto-close>
            <q-list dense style="min-width: 100px">
              <q-item clickable v-close-popup @click="openHelp('docs')">
                <q-item-section>Documentation</q-item-section>
              </q-item>
              <q-item clickable v-close-popup @click="openHelp('github')">
                <q-item-section>GitHub Repo</q-item-section>
              </q-item>
              <q-item clickable v-close-popup @click="openHelp('bug')">
                <q-item-section>Bug Report</q-item-section>
              </q-item>
              <q-item clickable v-close-popup @click="openHelp('feature')">
                <q-item-section>Feature Request</q-item-section>
              </q-item>
              <q-item clickable v-close-popup @click="openHelp('discord')">
                <q-item-section>Join Discord</q-item-section>
              </q-item>
            </q-list>
          </q-menu></UiButton>
      </q-btn-group>
      <div class="flex-1 min-w-0" />
                                       
      <q-dialog v-model="showEditCoreSettingsModal">
        <EditCoreSettings @close="showEditCoreSettingsModal = false" />
      </q-dialog>
                             
      <div class="p-4 gap-2">
        <q-dialog v-model="showInstallAgent">
          <InstallAgent @close="showInstallAgent = false" />
        </q-dialog>
      </div>
                                  
      <div class="p-4 gap-2">
        <q-dialog
          v-model="showUpdateAgentsModal"
          maximized
          transition-show="slide-up"
          transition-hide="slide-down"
        >
          <UpdateAgents @close="showUpdateAgentsModal = false" />
        </q-dialog>
      </div>
                            
      <div class="p-4 gap-2">
        <q-dialog v-model="showAdminManager">
          <AdminManager @close="showAdminManager = false" />
        </q-dialog>
      </div>
                                 
      <q-dialog v-model="showServerMaintenance">
        <ServerMaintenance @close="showMaintenance = false" />
      </q-dialog>
                        
      <q-dialog v-model="showCodeSign">
        <CodeSign @close="showCodeSign = false" />
      </q-dialog>
    </div>
  </div>
</template>

<script>
import mixins from "@/mixins/mixins";
import DialogWrapper from "@/components/ui/DialogWrapper.vue";
import DebugLog from "@/components/logs/DebugLog.vue";
import PendingActions from "@/components/logs/PendingActions.vue";
import ClientsManager from "@/components/clients/ClientsManager.vue";
import ClientsForm from "@/components/clients/ClientsForm.vue";
import SitesForm from "@/components/clients/SitesForm.vue";
import UpdateAgents from "@/components/modals/agents/UpdateAgents.vue";
import ScriptManager from "@/components/scripts/ScriptManager.vue";
import EditCoreSettings from "@/components/modals/coresettings/EditCoreSettings.vue";
import AlertsManager from "@/components/AlertsManager.vue";
import AutomationManager from "@/components/automation/AutomationManager.vue";
import AdminManager from "@/components/AdminManager.vue";
import InstallAgent from "@/components/modals/agents/InstallAgent.vue";
import AuditManager from "@/components/logs/AuditManager.vue";
import BulkAction from "@/components/modals/agents/BulkAction.vue";
import DeploymentTable from "@/components/clients/DeploymentTable.vue";
import ServerMaintenance from "@/components/modals/core/ServerMaintenance.vue";
import CodeSign from "@/components/modals/coresettings/CodeSign.vue";
import PermissionsManager from "@/components/accounts/PermissionsManager.vue";
import ClientHealthReport from "@/components/qdt/ClientHealthReport.vue";
import ReportArchive from "@/components/qdt/ReportArchive.vue";
import SnmpDevices from "@/components/qdt/SnmpDevices.vue";
import MobileDevices from "@/components/qdt/MobileDevices.vue";
import BackupStorage from "@/components/qdt/BackupStorage.vue";
import { openDialog } from "@/composables/dialog";
import BackupOverview from "@/components/qdt/BackupOverview.vue";
import MatrixChannels from "@/components/qdt/MatrixChannels.vue";

// eslint-disable-next-line @typescript-eslint/no-unused-vars
import { notifyWarning } from "@/utils/notify";
import { useConfigStore, useClientsStore } from "@/stores";
import { ChevronRight } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

export default {
  name: "FileBar",
  mixins: [mixins],
  components: {


    UiButton,

    ChevronRight,
    UpdateAgents,
    EditCoreSettings,
    InstallAgent,
    AdminManager,
    ServerMaintenance,
    CodeSign,
  },
  data() {
    return {
      showServerMaintenance: false,
      showUpdateAgentsModal: false,
      showEditCoreSettingsModal: false,
      showAdminManager: false,
      showInstallAgent: false,
      showCodeSign: false,
    };
  },
  computed: {
    hosted() {
      return useConfigStore().hosted;
    },
  },
  methods: {
    clearCache() {
      this.$axios
        .get("/core/clearcache/")
        .then((r) => this.notifySuccess(r.data));
    },
    bulkRecoverAgents() {
      this.$q
        .dialog({
          title: "Alle Go-Agents neu starten?",
          message:
            "Dies startet erreichbare Go-Agents neu. Offline oder fehlende Agents müssen manuell neu installiert werden.",
          cancel: true,
        })
        .onOk(() => {
          this.$axios
            .get("/agents/bulkrecovery/")
            .then((r) => this.notifySuccess(r.data));
        });
    },
    openHelp(mode) {
      let url;
      switch (mode) {
        case "github":
          url = "https://github.com/amidaware/tacticalrmm/";
          break;
        case "docs":
          url = "https://docs.tacticalrmm.com";
          break;
        case "bug":
          url =
            "https://github.com/amidaware/tacticalrmm/issues/new?template=bug_report.md";
          break;
        case "feature":
          url =
            "https://github.com/amidaware/tacticalrmm/issues/new?template=feature_request.md";
          break;
        case "discord":
          url = "https://discord.gg/upGTkWp";
          break;
      }
      window.open(url, "_blank");
    },
    showAutomationManager() {
      this.$q.dialog({
        component: AutomationManager,
      });
    },
    showAlertsManager() {
      this.$q.dialog({
        component: AlertsManager,
      });
    },
    showClientsManager() {
      this.$q
        .dialog({
          component: ClientsManager,
        })
        .onDismiss(() => useConfigStore().refreshDashboard(true));
    },
    showAddClientModal() {
      this.$q
        .dialog({
          component: ClientsForm,
        })
        .onOk(() => useClientsStore().loadTree());
    },
    showAddSiteModal() {
      this.$q
        .dialog({
          component: SitesForm,
        })
        .onOk(() => useClientsStore().loadTree());
    },
    showPermissionsManager() {
      this.$q.dialog({
        component: PermissionsManager,
      });
    },
    showAuditManager() {
      this.$q.dialog({
        component: DialogWrapper,
        componentProps: {
          vuecomponent: AuditManager,
          noCard: true,
          componentProps: {
            modal: true,
          },
          dialogProps: {
            maximized: true,
            ["transition-show"]: "slide-up",
            ["transition-hide"]: "slide-down",
          },
        },
      });
    },
    showScriptManager() {
      this.$q.dialog({
        component: ScriptManager,
      });
    },
    showQdtReports() {
      this.$q.dialog({
        component: ClientHealthReport,
      });
    },
    showReportArchive() {
      this.$q.dialog({
        component: ReportArchive,
      });
    },
    showSnmpDevices() {
      this.$q.dialog({
        component: SnmpDevices,
      });
    },
    showMobileDevices() {
      this.$q.dialog({ component: MobileDevices });
    },
    showBackupOverview() {
      this.$q.dialog({ component: BackupOverview });
    },
    showBackupStorage() {
      openDialog(BackupStorage, { width: "760px" });
    },
    showMatrixChannels() {
      this.$q.dialog({ component: MatrixChannels });
    },
    showBulkAction(mode) {
      this.$q.dialog({
        component: BulkAction,
        componentProps: {
          mode: mode,
        },
      });
    },
    showDebugLog() {
      this.$q.dialog({
        component: DialogWrapper,
        componentProps: {
          vuecomponent: DebugLog,
          noCard: true,
          componentProps: {
            modal: true,
          },
          dialogProps: {
            maximized: true,
            ["transition-show"]: "slide-up",
            ["transition-hide"]: "slide-down",
          },
        },
      });
    },
    showPendingActions() {
      this.$q.dialog({
        component: PendingActions,
      });
    },
    showDeployments() {
      this.$q.dialog({
        component: DeploymentTable,
      });
    },
    showReportsManager() {
      this.$q.dialog({
        component: ReportsManager,
      });
    },
  },
};
</script>

<style scoped>
.qdt-filebar {
  background: #171720;
  border-bottom: 1px solid rgba(224, 181, 148, 0.12);
  min-height: 34px;
}

.qdt-filebar :deep(.q-btn) {
  font-weight: 500;
  letter-spacing: 0.01em;
  color: rgba(255, 255, 255, 0.75);
  border-radius: 6px;
}

.qdt-filebar :deep(.q-btn:hover) {
  color: #e0b594;
  background: rgba(148, 21, 62, 0.14);
}
</style>
