<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide" maximized>
    <Card class="q-dialog-plugin">
      <q-bar class="no-print">
        <span>QDT Reports · Client Health</span>
        <q-space />
        <q-select
          dense
          filled
          dark
          emit-value
          map-options
          style="min-width: 260px"
          v-model="client"
          :options="clientOptions"
          label="Client"
          class="q-mr-sm"
          @update:model-value="generate"
        />
        <UiButton variant="ghost" :disable="!report" class="q-mr-sm" @click="print"><Printer class="h-4 w-4" />Drucken / PDF</UiButton>
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" @click="onDialogHide"><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>

      <q-linear-progress v-if="loading" indeterminate color="primary" />

      <CardHeader v-if="!report && !loading" class="text-center text-grey-6">
        Client oben auswählen, um den Report zu erzeugen.
      </CardHeader>

      <CardFooter v-if="report" id="qdt-report-content">
        <div class="qdt-report-header">
          <img
            src="@/assets/qdt-logo.svg"
            alt="QDT"
            class="qdt-report-logo"
          />
          <div>
            <div class="text-h5">{{ report.client.name }}</div>
            <div class="text-caption text-grey-6">
              Health Report · erstellt {{ formatDate(report.generated_at) }}
            </div>
          </div>
        </div>

        <div class="row q-col-gutter-md q-mt-md">
          <div class="col-6 col-md-2">
            <Card class="qdt-metric-card">
              <div class="qdt-metric-value">{{ report.summary.total_agents }}</div>
              <div class="qdt-metric-label">Agents</div>
            </Card>
          </div>
          <div class="col-6 col-md-2">
            <Card class="qdt-metric-card">
              <div
                class="qdt-metric-value"
                :class="report.summary.offline + report.summary.overdue > 0 ? 'text-negative' : 'text-positive'"
              >
                {{ report.summary.online }}/{{ report.summary.total_agents }}
              </div>
              <div class="qdt-metric-label">Online</div>
            </Card>
          </div>
          <div class="col-6 col-md-2">
            <Card class="qdt-metric-card">
              <div
                class="qdt-metric-value"
                :class="report.summary.patches_pending > 0 ? 'text-warning' : 'text-positive'"
              >
                {{ report.summary.patches_pending }}
              </div>
              <div class="qdt-metric-label">Patches offen</div>
            </Card>
          </div>
          <div class="col-6 col-md-2">
            <Card class="qdt-metric-card">
              <div class="qdt-metric-value">
                {{ report.summary.patches_installed_recently }}
              </div>
              <div class="qdt-metric-label">
                Installiert ({{ report.patch_lookback_days }}d)
              </div>
            </Card>
          </div>
          <div class="col-6 col-md-2">
            <Card class="qdt-metric-card">
              <div
                class="qdt-metric-value"
                :class="report.summary.checks_failing > 0 ? 'text-negative' : 'text-positive'"
              >
                {{ report.summary.checks_failing }}
              </div>
              <div class="qdt-metric-label">Checks fehlgeschlagen</div>
            </Card>
          </div>
          <div class="col-6 col-md-2">
            <Card class="qdt-metric-card">
              <div
                class="qdt-metric-value"
                :class="report.summary.open_alerts > 0 ? 'text-negative' : 'text-positive'"
              >
                {{ report.summary.open_alerts }}
              </div>
              <div class="qdt-metric-label">Offene Alerts</div>
            </Card>
          </div>
        </div>

        <div class="text-subtitle1 q-mt-lg q-mb-xs">Agents</div>
        <q-markup-table flat bordered dense>
          <thead>
            <tr>
              <th class="text-left">Hostname</th>
              <th class="text-left">Site</th>
              <th class="text-left">Status</th>
              <th class="text-left">OS</th>
              <th class="text-left">Zuletzt gesehen</th>
              <th class="text-right">Patches offen</th>
              <th class="text-right">Checks fehlgeschlagen</th>
              <th class="text-right">Alerts</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="agent in report.agents" :key="agent.hostname">
              <td class="text-left">{{ agent.hostname }}</td>
              <td class="text-left">{{ agent.site }}</td>
              <td class="text-left">
                <span :class="statusClass(agent.status)">{{ agent.status }}</span>
              </td>
              <td class="text-left">{{ agent.operating_system }}</td>
              <td class="text-left">{{ formatDate(agent.last_seen) }}</td>
              <td class="text-right">{{ agent.patches.pending }}</td>
              <td class="text-right">
                <span :class="agent.checks.failing > 0 ? 'text-negative' : ''">{{
                  agent.checks.failing
                }}</span>
              </td>
              <td class="text-right">
                <span :class="agent.open_alerts > 0 ? 'text-negative' : ''">{{
                  agent.open_alerts
                }}</span>
              </td>
            </tr>
          </tbody>
        </q-markup-table>

        <template v-if="report.alerts.length">
          <div class="text-subtitle1 q-mt-lg q-mb-xs">Offene Alerts</div>
          <q-markup-table flat bordered dense>
            <thead>
              <tr>
                <th class="text-left">Zeit</th>
                <th class="text-left">Host</th>
                <th class="text-left">Schwere</th>
                <th class="text-left">Meldung</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="(alert, idx) in report.alerts" :key="idx">
                <td class="text-left">{{ formatDate(alert.alert_time) }}</td>
                <td class="text-left">{{ alert.hostname }}</td>
                <td class="text-left">
                  <span :class="statusClass(alert.severity)">{{
                    alert.severity
                  }}</span>
                </td>
                <td class="text-left">{{ alert.message }}</td>
              </tr>
            </tbody>
          </q-markup-table>
        </template>
      </CardFooter>
    </Card>
  </q-dialog>
</template>

<script setup lang="ts">
import { ref, computed, onMounted } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useDialogPluginComponent } from "quasar";
import { useClientDropdown } from "@/composables/clients";
import { fetchClientHealthReport } from "@/api/qdtReports";
import { notifyError } from "@/utils/notify";
import { useConfigStore } from "@/stores";
import Card from "@/components/ui/Card.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";

const props = defineProps<{ clientId?: number }>();

defineEmits([...useDialogPluginComponent.emits]);
const { dialogRef, onDialogHide } = useDialogPluginComponent();
const formatDate = computed(() => useConfigStore().formatDate);

interface ClientHealthReportData {
  client: { id: number; name: string };
  generated_at: string;
  patch_lookback_days: number;
  summary: Record<string, number>;
  agents: Record<string, unknown>[];
  alerts: Record<string, unknown>[];
}

const { client, clientOptions, getClientOptions } = useClientDropdown(true);

const report = ref<ClientHealthReportData | null>(null);
const loading = ref(false);

function statusClass(value: string) {
  if (["offline", "overdue", "error"].includes(value)) return "text-negative";
  if (["warning"].includes(value)) return "text-warning";
  return "text-positive";
}

async function generate() {
  if (!client.value) return;
  loading.value = true;
  report.value = null;
  try {
    report.value = await fetchClientHealthReport(client.value);
  } catch (e) {
    notifyError("Report konnte nicht erzeugt werden.");
    console.error(e);
  }
  loading.value = false;
}

function print() {
  window.print();
}

onMounted(() => {
  if (props.clientId) {
    client.value = props.clientId;
    generate();
  } else {
    getClientOptions();
  }
});
</script>

<style scoped>
.qdt-report-header {
  display: flex;
  align-items: center;
  gap: 1rem;
}

.qdt-report-logo {
  height: 40px;
  width: auto;
}

.qdt-metric-card {
  padding: 0.75rem;
  text-align: center;
}

.qdt-metric-value {
  font-size: 1.75rem;
  font-weight: 600;
  line-height: 1.2;
}

.qdt-metric-label {
  font-size: 0.75rem;
  color: #9e9e9e;
  text-transform: uppercase;
  letter-spacing: 0.04em;
}

@media print {
  .no-print {
    display: none !important;
  }
}
</style>
