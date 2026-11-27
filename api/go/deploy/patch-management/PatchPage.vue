<template>
  <main class="mx-auto max-w-7xl space-y-6 p-4 sm:p-6">
    <header class="flex flex-wrap items-center justify-between gap-3">
      <div>
        <h1 class="text-lg font-semibold">Patch Management</h1>
        <p class="text-sm text-muted-foreground">{{ hostname || agentId }}</p>
      </div>
      <a href="/" class="text-sm underline underline-offset-4">Zur Geräteübersicht</a>
    </header>
    <PatchInventoryPanel :key="agentId" :agent-id="agentId" />
  </main>
</template>
<script setup>
import { computed, ref, watch } from "vue";
import { useRoute } from "vue-router";
import axios from "axios";
import PatchInventoryPanel from "@/components/agents/PatchInventoryPanel.vue";
const route = useRoute();
const agentId = computed(() => String(route.params.agent_id || ""));
const hostname = ref("");
let generation = 0;
watch(agentId, async id => {
  const request = ++generation;
  hostname.value = "";
  try {
    const { data } = await axios.get(`/agents/${encodeURIComponent(id)}/`);
    if (request === generation) hostname.value = data.hostname || "";
  } catch { /* Device metadata is optional; patch permissions are checked separately. */ }
}, { immediate: true });
</script>
