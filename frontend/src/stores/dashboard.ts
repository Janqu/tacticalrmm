import { defineStore } from "pinia";
import { ref, watch } from "vue";
import { Screen } from "quasar";
import { useDashWSConnection } from "@/websocket/websocket";

export interface WSAgentCount {
  total_server_count: number;
  total_server_offline_count: number;
  total_workstation_count: number;
  total_workstation_offline_count: number;
  days_until_cert_expires: number;
}

export const useDashboardStore = defineStore("dashboard", () => {
  // updated by dashboard.agentcount event
  const serverCount = ref(0);
  const serverOfflineCount = ref(0);
  const workstationCount = ref(0);
  const workstationOfflineCount = ref(0);
  const daysUntilCertExpires = ref(180);

  // table / tab heights (was vuex SET_SPLITTER)
  const tableHeight = ref("300px");
  const tabHeight = ref("300px");

  // dash colors (was vuex setDashInfoColor / setDashPositiveColor / etc.)
  const dashInfoColor = ref("info");
  const dashPositiveColor = ref("positive");
  const dashNegativeColor = ref("negative");
  const dashWarningColor = ref("warning");

  const { data } = useDashWSConnection();

  // watch for data ws data
  watch(data, (newValue) => {
    if (newValue.action === "dashboard.agentcount") {
      const incomingData = newValue.data as WSAgentCount;

      serverCount.value = incomingData.total_server_count;
      serverOfflineCount.value = incomingData.total_server_offline_count;
      workstationCount.value = incomingData.total_workstation_count;
      workstationOfflineCount.value =
        incomingData.total_workstation_offline_count;
      daysUntilCertExpires.value = incomingData.days_until_cert_expires;
    }
  });

  function setSplitter(val: number) {
    // top toolbar is 50px. filebar is 40px and agent filter tabs are 44px
    tableHeight.value = `${Screen.height - 50 - 40 - 78 - val}px`;
    // q-tabs are 37px
    tabHeight.value = `${val - 37}px`;
  }

  function setDashInfoColor(val: string) {
    dashInfoColor.value = val;
  }
  function setDashPositiveColor(val: string) {
    dashPositiveColor.value = val;
  }
  function setDashNegativeColor(val: string) {
    dashNegativeColor.value = val;
  }
  function setDashWarningColor(val: string) {
    dashWarningColor.value = val;
  }

  return {
    serverCount,
    serverOfflineCount,
    workstationCount,
    workstationOfflineCount,
    daysUntilCertExpires,
    tableHeight,
    tabHeight,
    dashInfoColor,
    dashPositiveColor,
    dashNegativeColor,
    dashWarningColor,
    setSplitter,
    setDashInfoColor,
    setDashPositiveColor,
    setDashNegativeColor,
    setDashWarningColor,
  };
});
