<template>
  <q-page>
    <FileBar />
    <q-splitter
      v-model="clientTreeSplitter"
      :style="{ height: `${$q.screen.height - 50 - 40}px` }"
    >
      <template v-slot:before>
        <div
          v-if="!treeReady"
          class="q-pa-sm q-gutter-sm text-center"
          style="height: 30vh"
        >
          <q-spinner size="40px" color="primary" />
        </div>
        <Card v-else
           class="qdt-card qdt-tree-panel m-2">
          <CardContent class="qdt-tree-header">
            <Workflow class="h-3 w-3 q-mr-sm text-primary" />
            <span class="text-weight-medium">Clients</span>
          </CardContent>
          <q-separator />
          <q-list class="qdt-tree-list">
            <q-item
              clickable
              v-ripple
              :active="allClientsActive"
              @click="clearTreeSelected"
              class="qdt-tree-item"
            >
              <q-item-section avatar>
                <Home />
              </q-item-section>
              <q-item-section>All Clients</q-item-section>
            </q-item>
            <q-tree
              ref="tree"
              :nodes="clientsTree"
              node-key="raw"
              no-nodes-label="No Clients"
              selected-color="primary"
              v-model:selected="selectedTree"
              @update:selected="refreshDashboard"
            >
              <template v-slot:default-header="props">
                <div class="row items-center">
                  <component :is="props.node.icon" class="q-mr-sm" />
                  <Tooltip>
                    <template #trigger>
                    <div>
                      {{ props.node.label }}
                    </div>
                    </template>
                      ID: {{ props.node.id }}<br />
                                            Agent Count:
                                            {{
                                              props.node.children
                                                ? props.node.client.agent_count
                                                : props.node.site.agent_count
                                            }}
                  </Tooltip>

                  <q-menu context-menu>
                    <q-list dense style="min-width: 200px">
                      <q-item
                        clickable
                        v-close-popup
                        @click="showEditModal(props.node)"
                      >
                        <q-item-section side>
                          <Pencil />
                        </q-item-section>
                        <q-item-section>Edit</q-item-section>
                      </q-item>
                      <q-item
                        clickable
                        v-close-popup
                        @click="showDeleteModal(props.node)"
                      >
                        <q-item-section side>
                          <Trash2 />
                        </q-item-section>
                        <q-item-section>Delete</q-item-section>
                      </q-item>

                      <q-separator></q-separator>

                      <q-item
                        v-if="props.node.children"
                        clickable
                        v-close-popup
                        @click="showAddSiteModal(props.node)"
                      >
                        <q-item-section side>
                          <Plus />
                        </q-item-section>
                        <q-item-section>Add Site</q-item-section>
                      </q-item>

                      <q-item
                        clickable
                        v-close-popup
                        @click="showToggleMaintenance(props.node)"
                      >
                        <q-item-section side>
                          <Construction />
                        </q-item-section>
                        <q-item-section>{{
                          props.node.color === "green"
                            ? "Disable Maintenance Mode"
                            : "Enable Maintenance Mode"
                        }}</q-item-section>
                      </q-item>

                      <q-item
                        v-if="props.node.children === undefined"
                        clickable
                        v-close-popup
                        @click="showInstallAgent(props.node)"
                      >
                        <q-item-section side>
                          <CloudDownload />
                        </q-item-section>
                        <q-item-section>Install Agent</q-item-section>
                      </q-item>

                      <q-item
                        clickable
                        v-close-popup
                        @click="showPolicyAdd(props.node)"
                      >
                        <q-item-section side>
                          <FileLock />
                        </q-item-section>
                        <q-item-section
                          >Assign Automation Policy</q-item-section
                        >
                      </q-item>

                      <q-item
                        clickable
                        v-close-popup
                        @click="showAlertTemplateAdd(props.node)"
                      >
                        <q-item-section side>
                          <AlertOctagon />
                        </q-item-section>
                        <q-item-section>Assign Alert Template</q-item-section>
                      </q-item>

                      <q-item clickable v-ripple @click="getURLActions">
                        <q-item-section side>
                          <ExternalLink />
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
                                runURLAction(
                                  props.node.id,
                                  action.id,
                                  props.node.children ? 'client' : 'site',
                                )
                              "
                            >
                              {{ action.name }}
                            </q-item>
                          </q-list>
                        </q-menu>
                      </q-item>

                                              
                      <q-item
                        clickable
                        v-close-popup
                        @click="runChecks(props.node)"
                      >
                        <q-item-section side>
                          <CheckCheck />
                        </q-item-section>
                        <q-item-section>Run Checks</q-item-section>
                      </q-item>

                      <q-item
                        clickable
                        v-if="
                          (props.node.children &&
                            $integrations?.clientMenuIntegrations?.length >
                              0) ||
                          (!props.node.children &&
                            $integrations?.siteMenuIntegrations.length > 0)
                        "
                      >
                        <q-item-section side>
                          <BarChart3 />
                        </q-item-section>
                        <q-item-section>Reporting</q-item-section>
                        <q-item-section side>
                          <ChevronRight />
                        </q-item-section>
                        <integrations-context-menu
                          :type="props.node.children ? 'client' : 'site'"
                          :id="props.node.id"
                        />
                      </q-item>

                      <q-separator></q-separator>

                      <q-item clickable v-close-popup>
                        <q-item-section>Close</q-item-section>
                      </q-item>
                    </q-list>
                  </q-menu>
                </div>
              </template>
            </q-tree>
          </q-list>
        </Card>
      </template>

      <template v-slot:after>
        <q-splitter
          v-model="innerModel"
          reverse
          unit="px"
          horizontal
          @update:model-value="updateSplitter"
          after-class="hide-scrollbar"
          before-class="hide-scrollbar"
          emit-immediately
        >
          <template v-slot:before>
            <div class="row items-center qdt-table-toolbar q-pa-sm">
              <q-tabs
                v-model="tab"
                dense
                no-caps
                inline-label
                class="qdt-table-tabs text-grey"
                active-color="primary"
                indicator-color="primary"
                align="left"
                narrow-indicator
              >
                <q-tab name="server" icon="fas fa-server" label="Servers" />
                <q-tab
                  name="workstation"
                  icon="computer"
                  label="Workstations"
                />
                <q-tab name="mixed" label="Mixed" />
              </q-tabs>
              <q-space />
              <q-input
                v-model="search"
                style="width: 420px"
                label="Search agents..."
                dense
                outlined
                clearable
                @clear="clearFilter"
                class="qdt-search-input"
              >
                <template v-slot:prepend>
                  <Search class="text-primary" />
                </template>
                <template v-slot:after>
                  <UiButton variant="ghost" :color="isFilteringTable ? 'green' : ''"><Filter class="h-4 w-4" /><q-menu>
                      <q-list dense>
                        <q-item-label header>Filter Agent Table</q-item-label>

                        <q-item>
                          <q-item-section side>
                            <q-checkbox v-model="filterChecksFailing" />
                          </q-item-section>

                          <q-item-section>
                            <q-item-label>Checks Failing</q-item-label>
                          </q-item-section>
                        </q-item>

                        <q-item>
                          <q-item-section side>
                            <q-checkbox v-model="filterPatchesPending" />
                          </q-item-section>

                          <q-item-section>
                            <q-item-label>Patches Pending</q-item-label>
                          </q-item-section>
                        </q-item>

                        <q-item>
                          <q-item-section side>
                            <q-checkbox v-model="filterActionsPending" />
                          </q-item-section>

                          <q-item-section>
                            <q-item-label>Actions Pending</q-item-label>
                          </q-item-section>
                        </q-item>

                        <q-item>
                          <q-item-section side>
                            <q-checkbox v-model="filterRebootNeeded" />
                          </q-item-section>

                          <q-item-section>
                            <q-item-label>Reboot Needed</q-item-label>
                          </q-item-section>
                        </q-item>

                        <q-item-label header>Availability</q-item-label>

                        <q-item>
                          <q-item-section side>
                            <q-radio val="all" v-model="filterAvailability" />
                          </q-item-section>

                          <q-item-section>
                            <q-item-label>Show All Agents</q-item-label>
                          </q-item-section>
                        </q-item>

                        <q-item>
                          <q-item-section side>
                            <q-radio
                              val="online"
                              v-model="filterAvailability"
                            />
                          </q-item-section>

                          <q-item-section>
                            <q-item-label>Show Online Only</q-item-label>
                          </q-item-section>
                        </q-item>

                        <q-item>
                          <q-item-section side>
                            <q-radio
                              val="offline"
                              v-model="filterAvailability"
                            />
                          </q-item-section>

                          <q-item-section>
                            <q-item-label>Show Offline Only</q-item-label>
                          </q-item-section>
                        </q-item>

                        <q-item>
                          <q-item-section side>
                            <q-radio
                              val="overdue"
                              v-model="filterAvailability"
                            />
                          </q-item-section>

                          <q-item-section>
                            <q-item-label>Show Overdue Only</q-item-label>
                          </q-item-section>
                        </q-item>

                        <q-item>
                          <q-item-section side>
                            <q-radio
                              val="offline_30days"
                              v-model="filterAvailability"
                            />
                          </q-item-section>

                          <q-item-section>
                            <q-item-label
                              >Show Offline for over 30 days</q-item-label
                            >
                          </q-item-section>
                        </q-item>
                      </q-list>

                      <div class="row no-wrap q-pa-md">
                        <div class="column">
                          <UiButton variant="default" v-close-popup
                             @click="applyFilter">Apply</UiButton>
                        </div>
                        <q-space />
                        <div class="column">
                          <UiButton variant="default" @click="clearFilter">Clear</UiButton>
                        </div>
                      </div>
                    </q-menu></UiButton>
                </template>
              </q-input>
            </div>
            <AgentTable
              :agents="filteredAgents"
              :columns="columns"
              :search="search"
              :visibleColumns="visibleColumns"
            />
          </template>
          <template v-slot:separator>
            <q-avatar
              color="primary"
              text-color="white"
              size="20px"
              icon="drag_indicator"
            />
          </template>
          <template v-slot:after>
            <SubTableTabs />
          </template>
        </q-splitter>
      </template>
    </q-splitter>

                                
    <q-dialog v-model="showInstallAgentModal" @hide="closeInstallAgent">
      <InstallAgent @close="closeInstallAgent" :sitepk="parseInt(sitePk)" />
    </q-dialog>
  </q-page>
</template>

<script>
import mixins from "@/mixins/mixins";
import { openURL } from "quasar";
import { mapState as piniaMapState } from "pinia";
import FileBar from "@/components/FileBar.vue";
import AgentTable from "@/components/AgentTable.vue";
import SubTableTabs from "@/components/SubTableTabs.vue";
import PolicyAdd from "@/components/automation/modals/PolicyAdd.vue";
import ClientsForm from "@/components/clients/ClientsForm.vue";
import SitesForm from "@/components/clients/SitesForm.vue";
import DeleteClient from "@/components/clients/DeleteClient.vue";
import InstallAgent from "@/components/modals/agents/InstallAgent.vue";
import AlertTemplateAdd from "@/components/modals/alerts/AlertTemplateAdd.vue";
import IntegrationsContextMenu from "@/components/ui/IntegrationsContextMenu.vue";
import Tooltip from "@/components/ui/Tooltip.vue";

import { removeClient, removeSite } from "@/api/clients";
import { useClientsStore, useAgentsStore, useDashboardStore, useConfigStore } from "@/stores";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import { Workflow, Home, Pencil, Trash2, Plus, Construction, CloudDownload, FileLock, AlertOctagon, ExternalLink, ChevronRight, CheckCheck, BarChart3, Search } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

export default {
  name: "DashboardView",
  components: {

















    UiButton,
















    Search,















    BarChart3,














    CheckCheck,













    ChevronRight,












    ExternalLink,











    AlertOctagon,










    FileLock,









    CloudDownload,








    Construction,







    Plus,






    Trash2,





    Pencil,




    Home,



    Workflow,


    CardContent,

    Card,
    FileBar,
    AgentTable,
    SubTableTabs,
    InstallAgent,
    IntegrationsContextMenu,
  
    Tooltip,},
  // allow child components to refresh table
  provide() {
    return {
      refreshDashboard: (clearTreeSelected, clearSubTable) => {
        if (clearSubTable) useClientsStore().destroySubTable();

        useConfigStore().refreshDashboard(clearTreeSelected);
      },
    };
  },
  mixins: [mixins],
  data() {
    return {
      showInstallAgentModal: false,
      sitePk: null,
      innerModel: (this.$q.screen.height - 82) / 2,
      search: this.$route.query.search ? this.$route.query.search : "",
      filterTextLength: 0,
      filterAvailability: "all",
      filterPatchesPending: false,
      filterActionsPending: false,
      filterChecksFailing: false,
      filterRebootNeeded: false,
      urlActions: [],
      columns: [
        {
          name: "smsalert",
          align: "left",
        },
        {
          name: "emailalert",
          align: "left",
        },
        {
          name: "dashboardalert",
          align: "left",
        },
        {
          name: "plat",
          label: "",
          field: "plat",
          sortable: true,
          align: "left",
        },
        {
          name: "mon-type",
          label: "",
          field: "monitoring_type",
          sortable: true,
          align: "left",
        },
        {
          name: "checks-status",
          align: "left",
          field: "checks",
          sortable: true,
          sort: (a, b) =>
            parseInt(b.failing) - parseInt(a.failing) ||
            parseInt(b.warning) - parseInt(a.warning) ||
            parseInt(b.info) - parseInt(a.info),
        },
        {
          name: "client_name",
          label: "Client",
          field: "client_name",
          sortable: true,
          align: "left",
        },
        {
          name: "site_name",
          label: "Site",
          field: "site_name",
          sortable: true,
          align: "left",
        },
        {
          name: "hostname",
          label: "Hostname",
          field: "hostname",
          sortable: true,
          align: "left",
        },
        {
          name: "description",
          label: "Description",
          field: "description",
          sortable: true,
          align: "left",
        },
        {
          name: "user",
          label: "User",
          field: "logged_username",
          sortable: true,
          align: "left",
        },
        {
          name: "italic",
          field: "italic",
        },
        {
          name: "patchespending",
          field: "has_patches_pending",
          align: "left",
          sortable: true,
        },
        {
          name: "pendingactions",
          field: "pending_actions_count",
          align: "left",
          sortable: true,
        },
        {
          name: "needs_reboot",
          field: "needs_reboot",
          align: "left",
          sortable: true,
        },
        {
          name: "agentstatus",
          field: "status",
          align: "left",
          sort: (a, b) => {
            const statusRank = {
              online: 0,
              offline: 1,
              overdue: 2,
            };
            return (statusRank[a] ?? 3) - (statusRank[b] ?? 3);
          },
          sortable: true,
        },
        {
          name: "last_seen",
          label: "Last Response",
          field: "last_seen",
          sortable: true,
          align: "left",
        },
        {
          name: "boot_time",
          label: "Boot Time",
          field: "boot_time",
          sortable: true,
          align: "left",
        },
      ],
      visibleColumns: [
        "smsalert",
        "plat",
        "mon-type",
        "emailalert",
        "dashboardalert",
        "checks-status",
        "client_name",
        "site_name",
        "hostname",
        "description",
        "user",
        "patchespending",
        "pendingactions",
        "agentstatus",
        "needs_reboot",
        "last_seen",
        "boot_time",
      ],
    };
  },
  watch: {
    search(newVal) {
      if (newVal === "") this.clearFilter();
      else if (newVal.length < this.filterTextLength) this.clearFilter();
    },
    selectedTree() {
      if (this.clearSearchWhenSwitching) this.clearFilter();
    },
    tab() {
      useAgentsStore().loadAgents();
    },
  },
  methods: {
    refreshDashboard() {
      useConfigStore().refreshDashboard();
    },
    updateSplitter(val) {
      useDashboardStore().setSplitter(val);
    },
    getTree() {
      useClientsStore().loadTree();
    },
    clearTreeSelected() {
      if (this.clearSearchWhenSwitching) this.clearFilter();
      useConfigStore().refreshDashboard(true);
    },
    showPolicyAdd(node) {
      this.$q
        .dialog({
          component: PolicyAdd,
          componentProps: {
            type: node.children ? "client" : "site",
            object: node.children ? node.client : node.site,
          },
        })
        .onOk(() => useClientsStore().loadTree());
    },
    showAddSiteModal(node) {
      this.$q
        .dialog({
          component: SitesForm,
          componentProps: {
            client: node.id,
          },
        })
        .onOk(() => useClientsStore().loadTree());
    },
    showEditModal(node) {
      let props = {};
      if (node.children) {
        props.client = { id: node.id, name: node.label };
      } else {
        props.site = { id: node.id, name: node.label, client: node.client };
      }

      this.$q
        .dialog({
          component: node.children ? ClientsForm : SitesForm,
          componentProps: node.children
            ? { client: node.client }
            : { site: node.site },
        })
        .onOk(() => useClientsStore().loadTree());
    },
    showDeleteModal(node) {
      if (
        (node.children && node.client.agent_count > 0) ||
        (!node.children && node.site.agent_count > 0)
      ) {
        this.$q
          .dialog({
            component: DeleteClient,
            componentProps: {
              object: node.children ? node.client : node.site,
              type: node.children ? "client" : "site",
            },
          })
          .onOk(this.clearTreeSelected);
      } else {
        this.$q
          .dialog({
            title: "Are you sure?",
            message: `Delete ${node.children ? "client" : "site"}: ${node.label}.`,
            cancel: true,
            ok: { label: "Delete", color: "negative" },
          })
          .onOk(async () => {
            this.$q.loading.show();
            try {
              const result = node.children
                ? await removeClient(node.id)
                : await removeSite(node.id);
              this.notifySuccess(result);
              this.clearTreeSelected();
            } catch (e) {
              console.error(e);
            }
            this.$q.loading.hide();
          });
      }
    },
    showInstallAgent(node) {
      this.sitePk = node.id;
      this.showInstallAgentModal = true;
    },
    closeInstallAgent() {
      this.showInstallAgentModal = false;
      this.sitePk = null;
    },
    showAlertTemplateAdd(node) {
      this.$q
        .dialog({
          component: AlertTemplateAdd,
          componentProps: {
            type: node.children ? "client" : "site",
            object: node.children ? node.client : node.site,
          },
        })
        .onOk(() => useConfigStore().refreshDashboard());
    },
    runChecks(node) {
      const target = node.children ? "client" : "site";
      this.$axios
        .post(`/checks/${target}/${node.id}/csbulkrun/`)
        .then((r) => {
          this.notifySuccess(r.data);
        })
        .catch((e) => {
          console.error(e);
        });
    },
    showToggleMaintenance(node) {
      let data = {
        id: node.id,
        type: node.raw.split("|")[0],
        action: node.color === "green" ? false : true,
      };

      this.$axios
        .post("/agents/maintenance/bulk/", data)
        .then((r) => {
          this.notifySuccess(r.data);
          useConfigStore().refreshDashboard();
          useAgentsStore().refreshSummaryTab = true;
        })
        .catch((e) => {
          console.error(e);
        });
    },
    clearFilter() {
      this.filterTextLength = 0;
      this.filterPatchesPending = false;
      this.filterRebootNeeded = false;
      this.filterChecksFailing = false;
      this.filterActionsPending = false;
      this.filterAvailability = "all";
      this.search = "";
    },
    applyFilter() {
      // clear search if availability changes to all
      if (
        this.filterAvailability === "all" &&
        (this.search.includes("is:online") ||
          this.search.includes("is:offline") ||
          this.search.includes("is:expired") ||
          this.search.includes("is:overdue"))
      )
        this.clearFilter();

      // don't apply filter if nothing is being filtered
      if (!this.isFilteringTable) return;

      let filterText = "";

      if (this.filterPatchesPending) {
        filterText += "is:patchespending ";
      }

      if (this.filterActionsPending) {
        filterText += "is:actionspending ";
      }

      if (this.filterChecksFailing) {
        filterText += "is:checksfailing ";
      }

      if (this.filterRebootNeeded) {
        filterText += "is:rebootneeded ";
      }

      if (this.filterAvailability !== "all") {
        if (this.filterAvailability === "online") {
          filterText += "is:online ";
        } else if (this.filterAvailability === "offline") {
          filterText += "is:offline ";
        } else if (this.filterAvailability === "offline_30days") {
          filterText += "is:expired ";
        } else if (this.filterAvailability === "overdue") {
          filterText += "is:overdue ";
        }
      }

      this.search = filterText;
      this.filterTextLength = filterText.length - 1;
    },
    getURLActions() {
      this.$axios.get("/core/urlaction/").then((r) => {
        this.urlActions = r.data
          .filter((action) => action.action_type === "web")
          .sort((a, b) => a.name.localeCompare(b.name));
        if (this.urlActions.length === 0) {
          this.notifyWarning(
            "No URL Actions configured. Go to Settings > Global Settings > URL Actions",
          );
        }
      });
    },
    runURLAction(id, action, model) {
      const data = {
        [model]: id,
        action: action,
      };
      this.$axios.patch("/core/urlaction/run/", data).then((r) => {
        openURL(r.data);
      });
    },
  },
  computed: {
    ...piniaMapState(useClientsStore, {
      clientsTree: "tree",
      treeReady: "treeReady",
    }),
    ...piniaMapState(useConfigStore, {
      clearSearchWhenSwitching: "clearSearchWhenSwitching",
    }),
    ...piniaMapState(useAgentsStore, { agents: "agents" }),
    clientTreeSplitter: {
      get() {
        return useClientsStore().clientTreeSplitter;
      },
      set(newVal) {
        useClientsStore().setClientTreeSplitter(newVal);
      },
    },
    tab: {
      get() {
        return useAgentsStore().defaultAgentTblTab;
      },
      set(newVal) {
        useAgentsStore().setDefaultAgentTblTab(newVal);
        useClientsStore().destroySubTable();
      },
    },
    selectedTree: {
      get() {
        return useClientsStore().selectedTree;
      },
      set(newVal) {
        useClientsStore().setSelectedTree(newVal);
        useClientsStore().destroySubTable();
      },
    },
    allClientsActive() {
      return this.selectedTree === "";
    },
    filteredAgents() {
      if (this.tab === "mixed") return this.agents;
      else return this.agents.filter((k) => k.monitoring_type === this.tab);
    },
    isFilteringTable() {
      return (
        this.filterPatchesPending ||
        this.filterActionsPending ||
        this.filterChecksFailing ||
        this.filterRebootNeeded ||
        this.filterAvailability !== "all"
      );
    },
  },
  mounted() {
    this.getTree();

    // set initial value for agent table and agent tabs
    useDashboardStore().setSplitter(this.innerModel);
  },
};
</script>

<style scoped>
.my-menu-link {
  color: white;
  background: lightgray;
}

.qdt-tree-panel {
  height: calc(100% - 1rem);
  display: flex;
  flex-direction: column;
  overflow: hidden;
}

.qdt-tree-header {
  display: flex;
  align-items: center;
  padding: 0.75rem 1rem;
  min-height: 48px;
}

.qdt-tree-list {
  flex: 1;
  overflow-y: auto;
  padding: 0.5rem;
}

.qdt-tree-item {
  border-radius: 8px;
  margin-bottom: 2px;
}

.qdt-table-toolbar {
  min-height: 56px;
  border-bottom: 1px solid $qdt-border-light;
  background: $qdt-surface-light;
}

body.body--dark .qdt-table-toolbar {
  border-color: $qdt-border-dark;
  background: $qdt-surface-dark;
}

.qdt-table-tabs :deep(.q-tab) {
  border-radius: 8px;
  min-height: 36px;
  padding: 0 1rem;
  margin: 0 2px;
}

.qdt-table-tabs :deep(.q-tab--active) {
  background: rgba($qdt-magenta, 0.08);
}

body.body--dark .qdt-table-tabs :deep(.q-tab--active) {
  background: rgba($qdt-peach, 0.12);
}

.qdt-search-input {
  max-width: 420px;
}

.qdt-search-input :deep(.q-field__control) {
  border-radius: 8px;
}
</style>
