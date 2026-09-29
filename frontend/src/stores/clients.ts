import axios from "axios";
import { defineStore } from "pinia";

export interface SiteNode {
  label: string;
  id: number;
  raw: string;
  header: string;
  icon: string;
  selectable: boolean;
  site: unknown;
  color?: string;
}

export interface ClientNode {
  label: string;
  id: number;
  raw: string;
  header: string;
  icon: string;
  children: SiteNode[];
  client: unknown;
  color?: string;
}

type TreeNode = ClientNode | SiteNode;

interface ClientsState {
  tree: TreeNode[];
  treeReady: boolean;
  selectedTree: string;
  selectedRow: number | null;
  clientTreeSort: "alphafail" | "alpha";
  clientTreeSplitter: number;
}

export const useClientsStore = defineStore("clients", {
  state: (): ClientsState => ({
    tree: [],
    treeReady: false,
    selectedTree: "",
    selectedRow: null,
    clientTreeSort: "alphafail",
    clientTreeSplitter: 20,
  }),

  getters: {
    allClientsSelected: (state) => !state.selectedTree,
    selectedAgentId: (state) => state.selectedRow,
    clientTreeSplitterModel: (state) => state.clientTreeSplitter,
  },

  actions: {
    async loadTree() {
      setTimeout(() => {
        axios
          .get("/clients/")
          .then((r) => {
            if (r.data.length === 0) {
              const router = (
                window as unknown as { __VUE_APP_ROUTER__?: unknown }
              ).__VUE_APP_ROUTER__;
              if (router) {
                (router as { push: (to: unknown) => void }).push({
                  name: "InitialSetup",
                });
              }
            }

            const output: ClientNode[] = [];
            for (const client of r.data) {
              const childSites: SiteNode[] = [];
              for (const site of client.sites) {
                const siteNode: SiteNode = {
                  label: site.name,
                  id: site.id,
                  raw: `Site|${site.id}`,
                  header: "generic",
                  icon: "apartment",
                  selectable: true,
                  site,
                };

                if (site.maintenance_mode) {
                  siteNode.color = "green";
                } else if (site.failing_checks.error) {
                  siteNode.color = "negative";
                } else if (site.failing_checks.warning) {
                  siteNode.color = "warning";
                }

                childSites.push(siteNode);
              }

              const clientNode: ClientNode = {
                label: client.name,
                id: client.id,
                raw: `Client|${client.id}`,
                header: "root",
                icon: "business",
                children: childSites,
                client,
              };

              if (client.maintenance_mode) clientNode.color = "green";
              else if (client.failing_checks.error) {
                clientNode.color = "negative";
              } else if (client.failing_checks.warning) {
                clientNode.color = "warning";
              }

              output.push(clientNode);
            }

            const sorted = output.sort((a, b) =>
              a.label.localeCompare(b.label),
            );

            if (this.clientTreeSort === "alphafail") {
              const failing = sorted.filter(
                (i) => i.color === "negative" || i.color === "warning",
              );
              const ok = sorted.filter(
                (i) => i.color !== "negative" && i.color !== "warning",
              );
              this.tree = [...failing, ...ok];
            } else {
              this.tree = sorted;
            }
            this.treeReady = true;
          })
          .catch(() => {
            this.treeReady = true;
          });
      }, 150);
    },

    async setClientTreeSplitter(val: number) {
      await axios.patch("/accounts/users/ui/", {
        client_tree_splitter: Math.trunc(val),
      });
      this.clientTreeSplitter = val;
    },

    setClientTreeSort(val: ClientsState["clientTreeSort"]) {
      this.clientTreeSort = val;
    },

    setSelectedTree(val: string) {
      this.selectedTree = val;
      this.selectedRow = null;
    },

    setActiveRow(agentId: number | null) {
      this.selectedRow = agentId;
    },

    destroySubTable() {
      this.selectedRow = null;
    },

    clearTreeSelected() {
      this.selectedTree = "";
    },
  },
});