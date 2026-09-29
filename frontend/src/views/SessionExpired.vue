<template>
  <div class="fixed-center text-center">
    <p class="text-faded">Your session has expired</p>
    <router-link to="/login"><UiButton variant="secondary" style="width: 200px">Login</UiButton></router-link>
  </div>
</template>

<script setup lang="ts">
import { onMounted } from "vue";
import { useAuthStore } from "@/stores/auth";
import { useDashWSConnection } from "@/websocket/websocket";
import UiButton from "@/components/ui/Button.vue";

// setup store
const auth = useAuthStore();

// setup websocket
const { close } = useDashWSConnection();

onMounted(async () => {
  await auth.logout();
  close();
});
</script>
