<template>
  <q-layout class="qdt-login-layout">
    <q-page-container>
      <q-page class="qdt-login-page row no-wrap">
                           
        <div class="qdt-hero col-grow gt-sm flex flex-center">
          <div class="qdt-hero__inner">
            <img
              src="@/assets/qdt-logo.svg"
              alt="QDT"
              class="qdt-hero__logo"
            />
            <div class="qdt-hero__tagline">
              Remote Monitoring &amp; Management
            </div>
            <div class="qdt-hero__sub">
              QDT RMM &middot; Q-DT Computer
            </div>
          </div>
        </div>

                                  
        <div class="qdt-login-pane flex flex-center col-shrink">
          <Card class="qdt-login-card">
            <CardHeader class="qdt-login-card__header">
              <img
                src="@/assets/qdt-logo.svg"
                alt="QDT"
                class="qdt-login-card__logo lt-md"
              />
              <div class="text-h5 text-weight-medium">Anmelden</div>
              <div class="text-caption text-grey-6 mt-1">
                QDT RMM Console
              </div>
            </CardHeader>

            <CardContent class="pt-0">
              <q-form
                ref="form"
                @submit.prevent="checkCreds"
                class="gap-4"
              >
                <q-input
                  outlined
                  v-model="credentials.username"
                  label="Benutzername"
                  autocomplete="username"
                  lazy-rules
                  :rules="[
                    (val) =>
                      (val && val.length > 0) || 'Pflichtfeld',
                  ]"
                >
                  <template v-slot:prepend>
                    <User />
                  </template>
                </q-input>

                <q-input
                  v-model="credentials.password"
                  outlined
                  :type="showPassword ? 'password' : 'text'"
                  label="Passwort"
                  autocomplete="current-password"
                  lazy-rules
                  :rules="[
                    (val) =>
                      (val && val.length > 0) || 'Pflichtfeld',
                  ]"
                >
                  <template v-slot:prepend>
                    <Lock />
                  </template>
                  <template v-slot:append>
                    <component :is="showPassword ? 'visibility_off' : 'visibility'" class="cursor-pointer" @click="showPassword = !showPassword" />
                  </template>
                </q-input>

                <UiButton variant="default" type="submit" class="full-width qdt-login-btn">Login</UiButton>
              </q-form>
            </CardContent>

            <CardContent v-if="ssoProviders?.length > 0" class="pt-0">
              <div class="qdt-divider">
                <span>oder weiter mit</span>
              </div>

              <div class="column gap-2 mt-2">
                <UiButton variant="outline" v-for="provider in ssoProviders" :key="provider.id" align="left" class="qdt-sso-btn" @click="openSSOProviderRedirect(provider.id)"><component :is="provider.icon ?? 'mdi-key'" class="h-4 w-4 mr-2 text-primary" />
                  {{ provider.name }}</UiButton>
              </div>
            </CardContent>

            <CardFooter class="qdt-login-card__footer">
              <div class="text-caption text-grey-6">
                &copy; {{ year }} Q-DT Computer
              </div>
            </CardFooter>
          </Card>
        </div>

                               
        <q-dialog persistent v-model="prompt">
          <Card class="qdt-2fa-card" style="min-width: 380px">
            <q-form ref="formToken" @submit.prevent="onSubmit">
              <CardHeader class="text-center">
                <Lock class="h-[48px] w-[48px] text-primary" />
                <div class="text-h6 mt-2">Zwei-Faktor-Code</div>
                <div class="text-caption text-grey-6 mt-1">
                  6-stelliger Code aus deiner Authenticator-App
                </div>
              </CardHeader>

              <CardFooter class="pt-0">
                <q-input
                  autofocus
                  outlined
                  autocomplete="one-time-code"
                  inputmode="numeric"
                  maxlength="6"
                  v-model="twofactor"
                  class="qdt-2fa-input"
                  :rules="[
                    (val) =>
                      (val && val.length > 0) || 'Pflichtfeld',
                  ]"
                />
              </CardFooter>

              <CardFooter class="px-4 pb-4 justify-end">
                <UiButton variant="ghost" v-close-popup>Abbrechen</UiButton>
                <UiButton variant="default" type="submit">Bestätigen</UiButton>
              </CardFooter>
            </q-form>
          </Card>
        </q-dialog>
      </q-page>
    </q-page-container>
  </q-layout>
</template>

<script setup lang="ts">
import { ref, reactive, onMounted, computed } from "vue";
import { type QForm, useQuasar } from "quasar";
import { useAuthStore } from "@/stores/auth";
import { useRouter } from "vue-router";
import {
  openSSOProviderRedirect,
  getSSOConfig,
  type SSOProviderConfig,
} from "@/ee/sso/api/sso";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import { User, Lock } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

const $q = useQuasar();
$q.dark.set(false);

const auth = useAuthStore();
const router = useRouter();

const form = ref<QForm | null>(null);
const formToken = ref<QForm | null>(null);

const credentials = reactive({ username: "", password: "" });
const twofactor = ref("");
const prompt = ref(false);
const showPassword = ref(true);
const ssoProviders = ref([] as SSOProviderConfig[]);
const year = computed(() => new Date().getFullYear());

async function checkCreds() {
  try {
    const { totp } = await auth.checkCredentials(credentials);

    if (!totp) {
      router.push({ name: "TOTPSetup" });
    } else {
      twofactor.value = "";
      prompt.value = true;
    }
  } catch (err) {
    console.error(err);
  }
}

async function onSubmit() {
  try {
    await auth.login({ ...credentials, twofactor: twofactor.value });
    if (auth.next) {
      router.push(auth.next);
      auth.next = null;
    } else {
      router.push({ name: "Dashboard" });
    }
  } catch (err) {
    console.error(err);
  } finally {
    form.value?.reset();
    formToken.value?.reset();
    prompt.value = false;
  }
}

onMounted(async () => {
  try {
    const result = await getSSOConfig();
    ssoProviders.value = result.data.socialaccount.providers;
  } catch (e) {
    console.error(e);
  }
});
</script>

<style scoped>
.qdt-login-layout {
  background: #171715;
}

.qdt-login-page {
  min-height: 100dvh;
  background-image: linear-gradient(rgba(15, 17, 19, 0.2), rgba(15, 17, 19, 0.55)),
    url("../assets/qdt-login-server-room.jpg");
  background-size: cover;
  background-position: center;
}

/* === Hero (left) === */
.qdt-hero {
  position: relative;
  color: #fff;
  overflow: hidden;
  flex: 1 1 60%;
}

.qdt-hero__inner {
  position: relative;
  z-index: 2;
  text-align: center;
  padding: 4rem 3rem;
  max-width: 600px;
}

.qdt-hero__logo {
  width: 80%;
  max-width: 380px;
  height: auto;
  filter: drop-shadow(0 6px 24px rgba(15, 17, 19, 0.5));
}

.qdt-hero__tagline {
  margin-top: 2rem;
  font-size: 1.5rem;
  font-weight: 300;
  letter-spacing: 0.02em;
  color: #e0b594;
}

.qdt-hero__sub {
  margin-top: 0.5rem;
  font-size: 0.85rem;
  letter-spacing: 0.18em;
  text-transform: uppercase;
  color: rgba(255, 255, 255, 0.75);
}

/* === Login card pane (right) === */
.qdt-login-pane {
  flex: 0 0 480px;
  background: rgba(250, 249, 247, 0.97);
  padding: 3rem 2rem;
}

@media (max-width: 1023px) {
  .qdt-login-pane {
    flex: 1 1 100%;
    background: transparent;
    padding: 2rem 1.25rem;
  }
}

.qdt-login-card {
  width: 100%;
  max-width: 400px;
  background: #fff;
  border-radius: 16px !important;
  padding: 2rem 2rem 1.25rem;
  box-shadow: 0 1px 2px rgba(15, 18, 23, 0.04),
    0 24px 48px -16px rgba(15, 18, 23, 0.08);
  border: 1px solid rgba(0, 0, 0, 0.04);
}

.qdt-login-card__header {
  text-align: center;
  padding-bottom: 1.5rem;
}

.qdt-login-card__logo {
  width: 70%;
  max-width: 240px;
  height: auto;
  margin: 0 auto 1.25rem;
  display: block;
}

.qdt-login-card__footer {
  text-align: center;
  padding-top: 1rem;
  border-top: 1px solid rgba(0, 0, 0, 0.05);
  margin-top: 0.5rem;
}

.qdt-login-btn {
  height: 44px;
  font-weight: 500;
  letter-spacing: 0.02em;
}

.qdt-sso-btn {
  height: 42px;
  font-weight: 500;
  border-color: rgba(0, 0, 0, 0.12) !important;
}

.qdt-sso-btn :deep(.q-btn__content) {
  justify-content: flex-start;
}

/* Divider with label */
.qdt-divider {
  display: flex;
  align-items: center;
  gap: 0.75rem;
  font-size: 0.8rem;
  color: #9e9e9e;
  letter-spacing: 0.04em;
  margin: 1.25rem 0 0.25rem;
}

.qdt-divider::before,
.qdt-divider::after {
  content: "";
  flex: 1;
  height: 1px;
  background: rgba(0, 0, 0, 0.08);
}

/* === 2FA Dialog === */
.qdt-2fa-card {
  border-radius: 16px;
  padding-top: 1.5rem;
}

.qdt-2fa-input :deep(input) {
  text-align: center;
  font-size: 1.5rem;
  letter-spacing: 0.5rem;
  font-feature-settings: "tnum";
}

/* === Keyboard focus === */
.qdt-login-btn:focus-visible,
.qdt-sso-btn:focus-visible {
  outline: 2px solid #e0b594;
  outline-offset: 2px;
}
</style>
