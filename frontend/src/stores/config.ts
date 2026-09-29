import axios from "axios";
import { Dark, LoadingBar } from "quasar";
import { defineStore } from "pinia";
import { formatDate } from "@/utils/format";
import { useAgentsStore } from "./agents";
import { useDashboardStore } from "./dashboard";
import { useClientsStore } from "./clients";

export interface RunCmdPlaceholders {
  cmd: string;
  powershell: string;
  shell: string;
}

interface ConfigState {
  dateFormat: string;
  currentTRMMVersion: string | null;
  latestTRMMVersion: string | null;
  aiProvider: string;
  runCmdPlaceholderText: RunCmdPlaceholders;
  serverScriptsEnabled: boolean;
  webTerminalEnabled: boolean;
  ssoEnabled: boolean;
  blockLocalUserLogon: boolean;
  showCommunityScripts: boolean;
  openAIIntegrationEnabled: boolean;
  hosted: boolean;
  noCodeSign: boolean;
  clearSearchWhenSwitching: boolean;
  needrefresh: boolean;
  tokenExpired: boolean;
}

const defaultPlaceholders: RunCmdPlaceholders = {
  cmd: "rmdir /S /Q C:\\Windows\\System32",
  powershell: "Remove-Item -Recurse -Force C:\\Windows\\System32",
  shell: "rm -rf --no-preserve-root /",
};

export const useConfigStore = defineStore("config", {
  state: (): ConfigState => ({
    dateFormat: "MMM-DD-YYYY - HH:mm",
    currentTRMMVersion: null,
    latestTRMMVersion: null,
    aiProvider: "openai",
    runCmdPlaceholderText: { ...defaultPlaceholders },
    serverScriptsEnabled: true,
    webTerminalEnabled: true,
    ssoEnabled: false,
    blockLocalUserLogon: false,
    showCommunityScripts: false,
    openAIIntegrationEnabled: false,
    hosted: false,
    noCodeSign: false,
    clearSearchWhenSwitching: false,
    needrefresh: false,
    tokenExpired: false,
  }),

  getters: {
    formatDate() {
      return (date: string | number | Date) => {
        return this.dateFormat
          ? formatDate(date, this.dateFormat)
          : formatDate(date);
      };
    },
  },

  actions: {
    async refreshDashboard(clearTreeSelected = false) {
      const clients = useClientsStore();
      if (clearTreeSelected || !clients.selectedTree) {
        clients.setSelectedTree("");
      }
      if (clearTreeSelected) clients.destroySubTable();

      await this.getDashInfo(false);
      const agents = useAgentsStore();
      await agents.loadAgents();
      await clients.loadTree();
    },

    async getDashInfo(edited = true) {
      const { data } = await axios.get("/core/dashinfo/");

      const dash = useDashboardStore();
      dash.setDashInfoColor(data.dash_info_color);
      dash.setDashPositiveColor(data.dash_positive_color);
      dash.setDashNegativeColor(data.dash_negative_color);
      dash.setDashWarningColor(data.dash_warning_color);

      if (edited) {
        LoadingBar.setDefaults({ color: data.loading_bar_color });
        this.clearSearchWhenSwitching = data.clear_search_when_switching;

        const agents = useAgentsStore();
        agents.setDefaultAgentTblTab(data.default_agent_tbl_tab);

        const clients = useClientsStore();
        clients.clientTreeSort = data.client_tree_sort;
        clients.clientTreeSplitter = data.client_tree_splitter;
      }

      Dark.set(data.dark_mode);
      this.currentTRMMVersion = data.trmm_version;
      this.latestTRMMVersion = data.latest_trmm_ver;

      const agents = useAgentsStore();
      agents.setAgentDblClickAction(data.dbl_click_action);
      agents.setUrlAction(data.url_action);

      this.showCommunityScripts = data.show_community_scripts;
      this.hosted = data.hosted;
      this.tokenExpired = data.token_is_expired;
      this.openAIIntegrationEnabled = data.open_ai_integration_enabled;
      this.aiProvider = data.ai_provider;
      this.runCmdPlaceholderText = data.run_cmd_placeholder_text;
      this.serverScriptsEnabled = data.server_scripts_enabled;
      this.webTerminalEnabled = data.web_terminal_enabled;
      this.blockLocalUserLogon = data.block_local_user_logon;

      this.dateFormat =
        data.date_format !== "" ? data.date_format : data.default_date_format;
    },

    async setShowCommunityScripts(data: boolean) {
      await axios.patch("/accounts/users/ui/", { show_community_scripts: data });
      this.showCommunityScripts = data;
    },

    setClearSearchWhenSwitching(val: boolean) {
      this.clearSearchWhenSwitching = val;
    },

    setLatestTRMMVersion(val: string) {
      this.latestTRMMVersion = val;
    },

    setCurrentTRMMVersion(val: string) {
      this.currentTRMMVersion = val;
    },

    setRefreshNeeded(action: boolean) {
      this.needrefresh = action;
    },

    setTokenExpired(action: boolean) {
      this.tokenExpired = action;
    },

    checkVer() {
      axios.get("/core/version/").then((r) => {
        const version = r.data;

        if (localStorage.getItem("rmmver")) {
          if (localStorage.getItem("rmmver") === version) {
            return;
          } else {
            localStorage.setItem("rmmver", "0.0.1");
            this.needrefresh = true;
          }
        } else {
          localStorage.setItem("rmmver", version);
          return;
        }
      });
    },

    reload() {
      localStorage.removeItem("rmmver");
      location.reload();
    },
  },
});