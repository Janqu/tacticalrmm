<template>
  <div v-if="!selectedAgent" class="p-2">No agent selected</div>
  <div v-else-if="agentPlatform.toLowerCase() !== 'windows'" class="p-2">
    Only supported for Windows agents at this time
  </div>
  <div v-else>
    <q-tabs
      v-model="tab"
      dense
      class="text-grey"
      active-color="primary"
      indicator-color="primary"
      align="justify"
      narrow-indicator
      no-caps
    >
      <q-tab name="os" label="Operating System" />
      <q-tab name="cpu" label="CPU" />
      <q-tab name="mem" label="Memory" />
      <q-tab name="usb" label="USB" />
      <q-tab name="bios" label="Bios" />
      <q-tab name="disk" label="Disks" />
      <q-tab name="comp_sys" label="Computer System" />
      <q-tab name="base_board" label="Motherboard" />
      <q-tab name="comp_sys_prod" label="Computer System Product" />
      <q-tab name="network_config" label="Network Config" />
      <q-tab name="graphics" label="Graphics" />
      <q-tab name="desktop_monitor" label="Monitors" />
      <q-tab name="network_adapter" label="Network Adapters" />
    </q-tabs>

    <Separator />

    <q-tab-panels v-model="tab">
      <q-tab-panel name="os">
        <WmiDetail :info="assets.os" />
      </q-tab-panel>
      <q-tab-panel name="cpu">
        <WmiDetail :info="assets.cpu" />
      </q-tab-panel>
      <q-tab-panel name="mem">
        <WmiDetail :info="assets.mem" />
      </q-tab-panel>
      <q-tab-panel name="usb">
        <USBDevices
          v-if="selectedAgent"
          :agent-id="selectedAgent"
          :agent-platform="agentPlatform"
        />
      </q-tab-panel>
      <q-tab-panel name="bios">
        <WmiDetail :info="assets.bios" />
      </q-tab-panel>
      <q-tab-panel name="disk">
        <WmiDetail :info="assets.disk" />
      </q-tab-panel>
      <q-tab-panel name="comp_sys">
        <WmiDetail :info="assets.comp_sys" />
      </q-tab-panel>
      <q-tab-panel name="base_board">
        <WmiDetail :info="assets.base_board" />
      </q-tab-panel>
      <q-tab-panel name="comp_sys_prod">
        <WmiDetail :info="assets.comp_sys_prod" />
      </q-tab-panel>
      <q-tab-panel name="network_config">
        <WmiDetail :info="assets.network_config" />
      </q-tab-panel>
      <q-tab-panel name="desktop_monitor">
        <WmiDetail :info="assets.desktop_monitor" />
      </q-tab-panel>
      <q-tab-panel name="graphics">
        <WmiDetail :info="assets.graphics" />
      </q-tab-panel>
      <q-tab-panel name="network_adapter">
        <WmiDetail :info="assets.network_adapter" />
      </q-tab-panel>
    </q-tab-panels>
  </div>
</template>

<script>
// composition imports
import { ref, computed, watch, onMounted } from "vue";
import { fetchAgent } from "@/api/agents";

// ui imports
import WmiDetail from "@/components/agents/WmiDetail.vue";
import USBDevices from "@/components/agents/USBDevices.vue";
import { useClientsStore, useAgentsStore } from "@/stores";
import Separator from "@/components/ui/Separator.vue";

export default {
  name: "AssetsTab",
  components: {
 Separator, WmiDetail, USBDevices },
  setup() {
    // setup vuex
    const selectedAgent = computed(() => useClientsStore().selectedRow);
    const agentPlatform = computed(() => useAgentsStore().agentPlatform);
    const loading = ref(false);

    // assets tab logic
    const assets = ref({});
    const tab = ref("os");

    async function getWMIData() {
      loading.value = true;
      const { wmi_detail } = await fetchAgent(selectedAgent.value);
      assets.value = wmi_detail;
      loading.value = false;
    }

    watch(selectedAgent, (newValue) => {
      if (newValue) {
        getWMIData();
      }
    });

    onMounted(() => {
      if (selectedAgent.value) getWMIData();
    });

    return {
      // reactive data
      assets,
      tab,
      selectedAgent,
      agentPlatform,
    };
  },
};
</script>
