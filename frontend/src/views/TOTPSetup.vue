<template>
  <div class="p-4">
    <div class="row">
      <div class="col"></div>
      <div class="col">
        <Card>
          <CardHeader class="row items-center">
            <div class="text-h6">Setup 2-Factor</div>
          </CardHeader>
          <CardContent v-if="qrUrl">
            <p>
              Scan the QR Code with your authenticator app and then click Finish
              to be redirected back to the signin page. If you navigate away
              from this page you 2FA signin will need to be reset!
            </p>
            <img :src="qrCode" alt="QR Code" />
          </CardContent>
          <CardFooter v-if="totpKey">
            <p>
              You can also use the below code to configure the authenticator
              manually.
            </p>
            <p>{{ totpKey }}</p>
          </CardFooter>
          <CardFooter class="justify-center">
            <UiButton variant="default" class="full-width" @click="logout" :loading="loading">Finish</UiButton>
          </CardFooter>
        </Card>
      </div>
      <div class="col"></div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, onMounted, onBeforeUnmount } from "vue";
import { useQuasar } from "quasar";
import { useAuthStore } from "@/stores/auth";
import { useRouter } from "vue-router";

import { useQRCode } from "@vueuse/integrations/useQRCode";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";

// setup quasar
const $q = useQuasar();

// setup auth store
const auth = useAuthStore();

// setup router
const router = useRouter();

const totpKey = ref("");
const qrUrl = ref("");
const clearToken = ref(true);
const loading = ref(false);

const qrCode = useQRCode(qrUrl);

async function getQRCodeData() {
  loading.value = true;

  try {
    const data = await auth.setupTotp();

    if (!data) {
      //don't logout user if totp is already set
      clearToken.value = false;
      router.push({ name: "Login" });
    } else {
      totpKey.value = data.totp_key;
      qrUrl.value = data.qr_url;
    }
  } finally {
    loading.value = false;
  }
}

async function logout() {
  await auth.logout();
  clearToken.value = false;
  router.push({ name: "Login" });
}

onMounted(() => {
  getQRCodeData();
  $q.dark.set(false);
});

onBeforeUnmount(async () => {
  if (clearToken.value) {
    await auth.logout();
  }
});
</script>
