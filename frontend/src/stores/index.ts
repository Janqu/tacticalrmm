import { createPinia } from "pinia";
import { useAuthStore } from "./auth";
import { useClientsStore } from "./clients";
import { useAgentsStore } from "./agents";
import { useDashboardStore } from "./dashboard";
import { useConfigStore } from "./config";

const pinia = createPinia();

export {
  pinia as default,
  useAuthStore,
  useClientsStore,
  useAgentsStore,
  useDashboardStore,
  useConfigStore,
};