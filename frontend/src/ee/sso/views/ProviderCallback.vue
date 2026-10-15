<!--
Copyright (c) 2023-present Amidaware Inc.
This file is subject to the EE License Agreement.
For details, see: https://license.tacticalrmm.com/ee
-->

<template>
  <div class="fixed-center text-center" v-if="error">
    <p class="text-faded">There was an error logging into your provider.</p>
    <q-btn color="secondary" style="width: 200px" to="/login"
      >Go back to Login</q-btn
    >
  </div>
</template>

<script lang="ts" setup>
import { ref } from "vue";
import { useRoute, useRouter } from "vue-router";
import { useAuthStore } from "@/stores/auth";
import { getSSOProviderToken } from "@/ee/sso/api/sso";

const route = useRoute();
const router = useRouter();
const auth = useAuthStore();
const error = ref(!!route.query.error);

function redirect() {
  if (auth.next) {
    router.push(auth.next);
    auth.next = null;
  } else {
    router.push({ name: "Dashboard" });
  }
}

// Exchange the SSO session (cookie set by the IdP callback) for a Knox token.
async function exchangeToken() {
  try {
    const data = await getSSOProviderToken();
    auth.token = data.token;
    auth.username = data.username;
    auth.name = data.name;
    auth.ssoLoginProvider = data.provider;
    redirect();
  } catch (e) {
    console.error(e);
    if (auth.loggedIn) redirect();
    else error.value = true;
  }
}

if (!error.value) exchangeToken();
</script>
