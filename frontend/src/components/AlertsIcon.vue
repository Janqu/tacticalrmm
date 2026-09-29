<template>
  <UiButton variant="ghost"><Bell class="h-4 w-4" /><q-badge v-if="alertsCount > 0" :color="badgeColor" floating transparent>{{
      alertsCountText()
    }}</q-badge>
    <q-menu class="qdt-alert-menu" :style="{ 'max-height': `${$q.screen.height - 100}px` }">
      <q-list separator class="qdt-alert-list">
        <q-item-label header class="qdt-alert-header">
          <Bell class="h-3 w-3 q-mr-xs" />
          Alerts
          <q-badge
            v-if="alertsCount > 0"
            :color="badgeColor"
            class="q-ml-sm"
            rounded
          >
            {{ alertsCountText() }}
          </q-badge>
        </q-item-label>
        <q-item v-if="alertsCount === 0" class="qdt-alert-item">
          <q-item-section class="text-grey">
            No New Alerts
          </q-item-section>
        </q-item>
        <q-item
          v-for="alert in topAlerts"
          :key="alert.id"
          class="qdt-alert-item"
          clickable
          v-close-popup
          :to="`/agents/${alert.agent_id}`"
        >
          <q-item-section>
            <q-item-label overline class="qdt-alert-source"
              >{{ alert.client }} &middot; {{ alert.site }} &middot;
              {{ alert.hostname }}</q-item-label
            >
            <q-item-label lines="2" class="qdt-alert-message">
              <component :is="alert.severity" class="h-3 w-3 q-mr-xs" :class="`text-${alertIconColor(alert.severity)}`" />
              {{ alert.message }}
            </q-item-label>
          </q-item-section>

          <q-item-section side top>
            <q-item-label caption class="qdt-alert-time">{{
              getTimeLapse(alert.alert_time)
            }}</q-item-label>
            <q-item-label class="qdt-alert-actions">
              <Tooltip :content="&quot;Snooze alert&quot;">
                <template #trigger>
                <UiButton variant="ghost" size="icon" aria-label="snooze" class="cursor-pointer" @click.stop.prevent="snoozeAlert(alert)"><Clock class="h-4 w-4" /></UiButton>
                </template>
              </Tooltip>
              <Tooltip :content="&quot;Resolve alert&quot;">
                <template #trigger>
                <UiButton variant="ghost" size="icon" aria-label="flag" class="cursor-pointer" @click.stop.prevent="resolveAlert(alert)"><Flag class="h-4 w-4" /></UiButton>
                </template>
              </Tooltip>
            </q-item-label>
          </q-item-section>
        </q-item>
        <q-item
          clickable
          v-close-popup
          @click="showOverview"
          class="qdt-alert-footer text-primary text-weight-medium"
        >
          <q-item-section>
            View All Alerts ({{ alertsCount }})
          </q-item-section>
          <q-item-section side>
            <ArrowRight class="h-3 w-3" />
          </q-item-section>
        </q-item>
      </q-list>
    </q-menu></UiButton>
</template>

<script>
import { useDashboardStore } from "@/stores/dashboard";
import { mapState as piniaMapState } from "pinia";
import Tooltip from "@/components/ui/Tooltip.vue";
import mixins from "@/mixins/mixins";
import AlertsOverview from "@/components/modals/alerts/AlertsOverview.vue";
import { getTimeLapse } from "@/utils/format";
import { Bell, ArrowRight } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

export default {
  components: {


 UiButton,

 ArrowRight,
 Bell, Tooltip },
  name: "AlertsIcon",
  mixins: [mixins],
  setup() {
    return {
      getTimeLapse,
    };
  },
  data() {
    return {
      alertsCount: 0,
      topAlerts: [],
      poll: null,
    };
  },
  computed: {
    ...piniaMapState(useDashboardStore, ["dashInfoColor", "dashWarningColor", "dashNegativeColor"]),
    badgeColor() {
      const severities = this.topAlerts.map((alert) => alert.severity);

      if (severities.includes("error")) return this.dash_negative_color;
      else if (severities.includes("warning")) return this.dash_warning_color;
      else return this.dash_info_color;
    },
  },
  methods: {
    getAlerts() {
      this.$axios.patch("alerts/", { top: 10 }).then((r) => {
        this.alertsCount = r.data.alerts_count;
        this.topAlerts = r.data.alerts;
      });
    },
    showOverview() {
      this.$q
        .dialog({
          component: AlertsOverview,
        })
        .onDismiss(() => {
          this.getAlerts();
        });
    },
    snoozeAlert(alert) {
      this.$q
        .dialog({
          title: "Snooze Alert",
          message: "How many days to snooze alert?",
          prompt: {
            model: "",
            type: "number",
            isValid: (val) => !!val && val > 0 && val < 9999,
          },
          cancel: true,
        })
        .onOk((days) => {
          this.$q.loading.show();

          const data = {
            id: alert.id,
            type: "snooze",
            snooze_days: days,
          };

          this.$axios
            .put(`alerts/${alert.id}/`, data)
            .then(() => {
              this.getAlerts();
              this.$q.loading.hide();
              this.notifySuccess(`The alert has been snoozed for ${days} days`);
            })
            .catch(() => {
              this.$q.loading.hide();
            });
        });
    },
    resolveAlert(alert) {
      this.$q.loading.show();

      const data = {
        id: alert.id,
        type: "resolve",
      };

      this.$axios
        .put(`alerts/${alert.id}/`, data)
        .then(() => {
          this.getAlerts();
          this.$q.loading.hide();
          this.notifySuccess("The alert has been resolved");
        })
        .catch(() => {
          this.$q.loading.hide();
        });
    },
    alertIconColor(severity) {
      if (severity === "error") return this.dash_negative_color;
      else if (severity === "warning") return this.dash_warning_color;
      else return this.dash_info_color;
    },
    alertsCountText() {
      if (this.alertsCount > 99) return "99+";
      else return this.alertsCount;
    },
    pollAlerts() {
      this.poll = setInterval(() => {
        this.getAlerts();
      }, 60 * 1 * 1000);
    },
  },
  mounted() {
    this.getAlerts();
    this.pollAlerts();
  },
  beforeUnmount() {
    clearInterval(this.poll);
  },
};
</script>

<style scoped>
.qdt-alert-menu {
  min-width: 360px;
  border-radius: 12px;
}

.qdt-alert-header {
  display: flex;
  align-items: center;
  padding: 0.75rem 1rem;
  font-weight: 600;
  letter-spacing: 0.02em;
}

.qdt-alert-item {
  padding: 0.75rem 1rem;
  transition: background-color 0.15s ease;
}

.qdt-alert-source {
  font-size: 0.75rem;
  letter-spacing: 0.02em;
  opacity: 0.85;
}

.qdt-alert-message {
  font-size: 0.9rem;
  line-height: 1.35;
  margin-top: 0.25rem;
}

.qdt-alert-time {
  font-size: 0.75rem;
  margin-bottom: 0.25rem;
}

.qdt-alert-actions :deep(.q-btn) {
  color: rgba(0, 0, 0, 0.45);
}

body.body--dark .qdt-alert-actions :deep(.q-btn) {
  color: rgba(255, 255, 255, 0.5);
}

.qdt-alert-actions :deep(.q-btn:hover) {
  color: $primary;
}

.qdt-alert-footer {
  justify-content: center;
  min-height: 44px;
}
</style>
