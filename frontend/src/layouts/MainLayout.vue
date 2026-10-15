<template>
  <q-layout view="hHh lpR fFf">
    <q-header elevated class="bg-grey-9 text-white">
      <q-banner
        v-if="needRefresh"
        inline-actions
        class="qdt-banner qdt-banner--danger text-white text-center"
      >
        You are viewing an outdated version of this page.
        <UiButton variant="default" @click="useConfigStore().reload()"><RefreshCw class="h-4 w-4" />Refresh</UiButton>
      </q-banner>
      <q-banner
        v-if="!hosted && tokenExpired"
        inline-actions
        class="qdt-banner qdt-banner--warning text-black text-center"
      >
        <AlertTriangle class="h-8 w-8" />
        <span
          ><br />Your license is currently inactive, usually due to a payment
          issue.<br /><br />To restore access, please update your payment
          method.<br /><br />
          If you’ve intentionally cancelled your sponsorship, you can remove
          your license key to stop seeing this message.<br /><br />
          If you need help, please contact our support team at
          <a
            href="https://support.amidaware.com"
            target="_blank"
            rel="noopener"
            class="text-primary"
            >https://support.amidaware.com</a
          ><br /><br
        /></span>
        <UiButton variant="default" @click="useConfigStore().reload()"><RefreshCw class="h-4 w-4" />Refresh</UiButton>
      </q-banner>
      <q-toolbar>
        <UiButton variant="ghost" size="icon" aria-label="refresh" @click="useConfigStore().refreshDashboard()" v-if="$route.name === 'Dashboard'"><RefreshCw class="h-4 w-4" /></UiButton>
        <UiButton variant="ghost" v-else
           @click="$router.push({ name: 'Dashboard' })"><LayoutDashboard class="h-4 w-4" /><q-tooltip>Back to Dashboard</q-tooltip></UiButton>
        <q-toolbar-title class="qdt-toolbar-title">
          <img
            src="@/assets/qdt-logo.svg"
            alt="QDT"
            class="qdt-toolbar-logo"
          />
          <span class="qdt-toolbar-text">QDT RMM</span>
          <span class="text-overline ml-2 qdt-toolbar-version"
            >v{{ currentTRMMVersion }}</span
          >
                               
          <q-chip
            v-if="updateAvailable"
            class="text-overline ml-2"
            :color="dash_warning_color"
            icon="update"
            dense
            ><a :href="latestReleaseURL" target="_blank"
              >v{{ latestTRMMVersion }} available</a
            ></q-chip
          >
                                           
          <q-chip
            v-if="daysUntilCertExpires <= 15"
            dense
            :color="dash_negative_color"
            text-color="black"
            icon="warning"
            >SSL certificate expires in {{ daysUntilCertExpires }} days</q-chip
          >
        </q-toolbar-title>
        <div class="qdt-toolbar-actions">
                                        
          <q-toggle
            v-model="darkMode"
            checked-icon="nights_stay"
            unchecked-icon="wb_sunny"
          />
                                      
          <UiButton variant="ghost" v-if="!hosted" @click="openWebTerm" style="font-size: 16px">>_</UiButton>
                               
          <q-chip class="cursor-pointer">
            <q-avatar size="md" icon="devices" color="primary" />
            <q-tooltip :delay="600" anchor="top middle" self="top middle"
              >Agent Count</q-tooltip
            >
            {{ serverCount + workstationCount }}
            <q-menu>
              <q-list dense>
                <q-item-label header>Servers</q-item-label>
                <q-item>
                  <q-item-section avatar>
                    <Server class="h-4 w-4 text-primary" />
                  </q-item-section>

                  <q-item-section no-wrap>
                    <q-item-label>Total: {{ serverCount }}</q-item-label>
                  </q-item-section>
                </q-item>
                <q-item>
                  <q-item-section avatar>
                    <PowerOff class="h-4 w-4" />
                  </q-item-section>

                  <q-item-section no-wrap>
                    <q-item-label
                      >Offline: {{ serverOfflineCount }}</q-item-label
                    >
                  </q-item-section>
                </q-item>
                <q-item-label header>Workstations</q-item-label>
                <q-item>
                  <q-item-section avatar>
                    <Monitor class="h-4 w-4 text-primary" />
                  </q-item-section>

                  <q-item-section no-wrap>
                    <q-item-label>Total: {{ workstationCount }}</q-item-label>
                  </q-item-section>
                </q-item>
                <q-item>
                  <q-item-section avatar>
                    <PowerOff class="h-4 w-4" />
                  </q-item-section>

                  <q-item-section no-wrap>
                    <q-item-label
                      >Offline: {{ workstationOfflineCount }}</q-item-label
                    >
                  </q-item-section>
                </q-item>
              </q-list>
            </q-menu>
          </q-chip>

          <AlertsIcon />

          <q-btn-dropdown flat no-caps stretch :label="displayName || ''">
            <q-list>
              <q-item
                clickable
                v-ripple
                @click="showUserPreferences"
                v-close-popup
              >
                <q-item-section>
                  <q-item-label>Preferences</q-item-label>
                </q-item-section>
              </q-item>
              <q-item clickable>
                <q-item-section>Account</q-item-section>
                <q-item-section side>
                  <ChevronRight />
                </q-item-section>

                <q-menu anchor="top end" self="top start">
                  <q-list>
                    <q-item
                      clickable
                      v-ripple
                      @click="resetPassword"
                      v-close-popup
                    >
                      <q-item-section>
                        <q-item-label>Reset Password</q-item-label>
                      </q-item-section>
                    </q-item>
                    <q-item clickable v-ripple @click="reset2FA" v-close-popup>
                      <q-item-section>
                        <q-item-label>Reset 2FA</q-item-label>
                      </q-item-section>
                    </q-item>
                  </q-list>
                </q-menu>
              </q-item>
              <q-item to="/expired" exact>
                <q-item-section>
                  <q-item-label>Logout</q-item-label>
                </q-item-section>
              </q-item>
            </q-list>
          </q-btn-dropdown>
        </div>
      </q-toolbar>
    </q-header>
    <q-page-container>
      <router-view />
    </q-page-container>
  </q-layout>
</template>
<script setup lang="ts">
// composition imports
import { computed, onMounted, onBeforeUnmount, ref } from "vue";
import { useQuasar } from "quasar";
import { useDashboardStore } from "@/stores/dashboard";
import { useAuthStore } from "@/stores/auth";
import { storeToRefs } from "pinia";
import { resetTwoFactor } from "@/api/accounts";
import { notifyError, notifySuccess } from "@/utils/notify";
import axios from "axios";

// webtermn
import { checkWebTermPerms, openWebTerminal } from "@/api/core";

// ui imports
import AlertsIcon from "@/components/AlertsIcon.vue";
import UserPreferences from "@/components/modals/coresettings/UserPreferences.vue";
import ResetPass from "@/components/accounts/ResetPass.vue";
import AreYouSureDialog from "@/components/ui/AreYouSureDialog.vue";
import { useConfigStore } from "@/stores";
import { openDialog } from "@/composables/dialog";
import { AlertTriangle, Server, PowerOff, Monitor, ChevronRight } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;
const $q = useQuasar();

const {
  serverCount,
  serverOfflineCount,
  workstationCount,
  workstationOfflineCount,
  daysUntilCertExpires,
} = storeToRefs(useDashboardStore());

const { displayName } = storeToRefs(useAuthStore());

const darkMode = computed({
  get: () => {
    return $q.dark.isActive;
  },
  set: (value) => {
    axios.patch("/accounts/users/ui/", { dark_mode: value });
    $q.dark.set(value);
  },
});

const currentTRMMVersion = computed(() => useConfigStore().currentTRMMVersion);
const latestTRMMVersion = computed(() => useConfigStore().latestTRMMVersion);
const needRefresh = computed(() => useConfigStore().needrefresh);
const hosted = computed(() => useConfigStore().hosted);
const tokenExpired = computed(() => useConfigStore().tokenExpired);
const dash_warning_color = computed(() => useDashboardStore().dashWarningColor);
const dash_negative_color = computed(() => useDashboardStore().dashNegativeColor);

const latestReleaseURL = computed(() => {
  return latestTRMMVersion.value
    ? `https://github.com/amidaware/tacticalrmm/releases/tag/v${latestTRMMVersion.value}`
    : "";
});

function showUserPreferences() {
  $q.dialog({
    component: UserPreferences,
  }).onOk(() => useConfigStore().getDashInfo());
}

function resetPassword() {
  openDialog(ResetPass, {
  });
}

function reset2FA() {
  openDialog(AreYouSureDialog, {
    persistent: true,
    componentProps: {
      title: "Reset 2FA",
      message: "Are you sure you would like to reset your 2FA token?",
      okLabel: "Reset",
    },
  }).onOk(async () => {
    try {
      const ret = await resetTwoFactor();
      notifySuccess(ret, 3000);
    } catch {}
  });
}

async function openWebTerm() {
  try {
    const { message, status } = await checkWebTermPerms();
    if (status === 412) {
      notifyError(message);
    } else {
      openWebTerminal();
    }
  } catch (e) {
    console.error(e);
  }
}

const updateAvailable = computed(() => {
  if (
    latestTRMMVersion.value === "error" ||
    hosted.value ||
    currentTRMMVersion.value?.includes("-dev")
  )
    return false;
  return currentTRMMVersion.value !== latestTRMMVersion.value;
});

const poll = ref(null);

function livePoll() {
  poll.value = setInterval(
    () => {
      useConfigStore().checkVer();
      useConfigStore().getDashInfo(false);
    },
    60 * 4 * 1000,
  );
}

onMounted(() => {
  useConfigStore().getDashInfo();
  useConfigStore().checkVer();
  livePoll();
});

onBeforeUnmount(() => {
  clearInterval(poll.value);
});
</script>

<style scoped>
.qdt-toolbar-title {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  letter-spacing: 0.01em;
}

.qdt-toolbar-logo {
  height: 26px;
  width: auto;
  /* keep peach/magenta visible on dark header */
  filter: drop-shadow(0 1px 2px rgba(0, 0, 0, 0.4));
}

.qdt-toolbar-text {
  font-weight: 500;
  font-size: 1rem;
}

.qdt-toolbar-version {
  color: rgba(224, 181, 148, 0.85);
  letter-spacing: 0.06em;
}

.qdt-toolbar-actions {
  display: flex;
  align-items: center;
  gap: 10px;
}

.qdt-toolbar-actions :deep(.q-btn:not(.q-btn-dropdown)) {
  border-radius: 6px;
}

.qdt-toolbar-actions :deep(.q-btn:hover) {
  color: #e0b594;
}

.qdt-toolbar-actions :deep(.q-chip) {
  background: rgba(255, 255, 255, 0.06);
  transition: background-color 0.15s ease;
}

.qdt-toolbar-actions :deep(.q-chip:hover) {
  background: rgba(148, 21, 62, 0.22);
}

.qdt-banner {
  border-radius: 0;
  padding: 0.5rem 1rem;
}

.qdt-banner :deep(.q-banner__actions) {
  align-items: center;
}

.qdt-banner--danger {
  background: linear-gradient(90deg, #c92a4f 0%, #a61e3b 100%) !important;
}

.qdt-banner--warning {
  background: linear-gradient(90deg, #f2a93b 0%, #e0952a 100%) !important;
}
</style>
