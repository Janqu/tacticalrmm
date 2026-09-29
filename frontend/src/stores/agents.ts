import axios from "axios";
import { defineStore } from "pinia";
import { useClientsStore } from "./clients";

interface AgentsState {
  agents: unknown[];
  agentTableLoading: boolean;
  agentPlatform: "windows" | "linux" | "mac" | "freebsd";
  defaultAgentTblTab: string | null;
  refreshSummaryTab: boolean;
  agentDblClickAction: string;
  agentUrlAction: unknown;
}

export const useAgentsStore = defineStore("agents", {
  state: (): AgentsState => ({
    agents: [],
    agentTableLoading: false,
    agentPlatform: "windows",
    defaultAgentTblTab: null,
    refreshSummaryTab: false,
    agentDblClickAction: "",
    agentUrlAction: null,
  }),

  actions: {
    async loadAgents() {
      this.agentTableLoading = true;
      const clients = useClientsStore();

      let localParams: string | null = null;
      if (this.defaultAgentTblTab !== "mixed") {
        localParams = `?monitoring_type=${this.defaultAgentTblTab}`;
      }

      if (clients.selectedTree.includes("Client")) {
        localParams = `${localParams ?? "?"}&client=${clients.selectedTree.split("|")[1]}`;
      } else if (clients.selectedTree.includes("Site")) {
        localParams = `${localParams ?? "?"}&site=${clients.selectedTree.split("|")[1]}`;
      }

      try {
        const { data } = await axios.get(
          `/agents/${localParams ? localParams : ""}`,
        );
        this.agents = data;
      } catch (e) {
        console.error(e);
      }

      this.agentTableLoading = false;
    },

    setAgentPlatform(platform: AgentsState["agentPlatform"]) {
      this.agentPlatform = platform;
    },

    setDefaultAgentTblTab(tab: string | null) {
      this.defaultAgentTblTab = tab;
      const clients = useClientsStore();
      clients.destroySubTable();
    },

    setRefreshSummaryTab(val: boolean) {
      this.refreshSummaryTab = val;
    },

    setAgentDblClickAction(action: string) {
      this.agentDblClickAction = action;
    },

    setUrlAction(action: unknown) {
      this.agentUrlAction = action;
    },
  },
});