<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide" maximized>
    <Card class="q-dialog-plugin">
      <div class="no-print flex items-center gap-2 border-b bg-muted/40 px-3 py-2">
        <span class="text-sm font-semibold">QDT Reports · {{ templateLabel }}</span>
        <div class="flex-1"></div>
        <UiButton v-if="report?.topic" variant="ghost" size="sm" @click="exportCsv"><Download class="h-4 w-4" />CSV</UiButton>
        <UiButton variant="ghost" size="sm" :disabled="!report" @click="print"><Printer class="h-4 w-4" />Drucken / PDF</UiButton>
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
            <UiButton variant="ghost" size="icon" aria-label="close" @click="onDialogHide"><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </div>

      <div class="no-print grid gap-3 border-b px-3 py-3 sm:grid-cols-2 lg:grid-cols-4">
        <label class="space-y-1 text-sm">
          <span class="font-medium">Kunde</span>
          <Select v-model="client" :options="clientOptions" placeholder="Kunde wählen" @update:model-value="generate" />
        </label>
        <label class="space-y-1 text-sm">
          <span class="font-medium">Vorlage</span>
          <Select v-model="template" :options="templateOptions" @update:model-value="generate" />
          <span class="block text-xs text-muted-foreground">{{ templateDescription }}</span>
        </label>
        <label class="space-y-1 text-sm">
          <span class="font-medium">Gerätetyp</span>
          <Select v-model="monitoringType" :options="monitoringOptions" @update:model-value="generate" />
        </label>
        <label v-if="template === 'backup'" class="space-y-1 text-sm">
          <span class="font-medium">RPO-Ziel (Stunden)</span>
          <Input v-model.number="rpoHours" type="number" min="1" max="8760" @blur="generate" />
        </label>
        <label v-if="template === 'low_ram' || template === 'inventory'" class="space-y-1 text-sm">
          <span class="font-medium">RAM unter (GB)</span>
          <Input v-model.number="ramBelowGb" type="number" min="1" max="4096" @blur="generate" />
        </label>
        <label v-if="template === 'low_disk' || template === 'inventory'" class="space-y-1 text-sm">
          <span class="font-medium">Frei unter (%)</span>
          <Input v-model.number="diskFreeBelowPercent" type="number" min="1" max="100" @blur="generate" />
        </label>
        <label v-if="template === 'software'" class="space-y-1 text-sm">
          <span class="font-medium">Software enthält</span>
          <Input v-model="softwareQuery" maxlength="120" @blur="generate" />
        </label>
        <label v-if="showPatchWindow" class="space-y-1 text-sm">
          <span class="font-medium">Patch-Zeitraum (Tage)</span>
          <Input v-model.number="patchDays" type="number" min="1" max="365" @blur="generate" />
        </label>
      </div>

      <div v-if="loading" class="h-1 w-full overflow-hidden bg-muted" role="status" aria-label="Bericht wird erzeugt">
        <div class="h-full w-1/3 animate-pulse bg-primary"></div>
      </div>

      <CardHeader v-if="!report && !loading" class="text-center text-muted-foreground">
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
            <div class="text-xl font-semibold">{{ report.client.name }}</div>
            <div class="text-xs text-muted-foreground">
              Health Report · erstellt {{ formatDate(report.generated_at) }}
            </div>
          </div>
        </div>

        <div class="mt-4 grid gap-3 grid-cols-2 md:grid-cols-6">
          <div>
            <Card class="qdt-metric-card">
              <div class="qdt-metric-value">{{ report.summary.total_agents }}</div>
              <div class="qdt-metric-label">Agents</div>
            </Card>
          </div>
          <div>
            <Card class="qdt-metric-card">
              <div
                class="qdt-metric-value"
                :class="report.summary.offline + report.summary.overdue > 0 ? 'text-destructive' : 'text-emerald-600'"
              >
                {{ report.summary.online }}/{{ report.summary.total_agents }}
              </div>
              <div class="qdt-metric-label">Online</div>
            </Card>
          </div>
          <div>
            <Card class="qdt-metric-card">
              <div
                class="qdt-metric-value"
                :class="report.summary.patches_pending > 0 ? 'text-amber-600' : 'text-emerald-600'"
              >
                {{ report.summary.patches_pending }}
              </div>
              <div class="qdt-metric-label">Patches offen</div>
            </Card>
          </div>
          <div>
            <Card class="qdt-metric-card">
              <div class="qdt-metric-value">
                {{ report.summary.patches_installed_recently }}
              </div>
              <div class="qdt-metric-label">
                Installiert ({{ report.patch_lookback_days }}d)
              </div>
            </Card>
          </div>
          <div>
            <Card class="qdt-metric-card">
              <div
                class="qdt-metric-value"
                :class="report.summary.checks_failing > 0 ? 'text-destructive' : 'text-emerald-600'"
              >
                {{ report.summary.checks_failing }}
              </div>
              <div class="qdt-metric-label">Checks fehlgeschlagen</div>
            </Card>
          </div>
          <div>
            <Card class="qdt-metric-card">
              <div
                class="qdt-metric-value"
                :class="report.summary.open_alerts > 0 ? 'text-destructive' : 'text-emerald-600'"
              >
                {{ report.summary.open_alerts }}
              </div>
              <div class="qdt-metric-label">Offene Alerts</div>
            </Card>
          </div>
        </div>

        <template v-if="report.topic">
          <div class="mt-4 grid gap-3 grid-cols-2 md:grid-cols-6">
            <div v-for="metric in report.topic.metrics" :key="metric.key">
              <Card class="qdt-metric-card">
                <div class="qdt-metric-value">{{ metric.value }}</div>
                <div class="qdt-metric-label">{{ metric.label }}</div>
              </Card>
            </div>
          </div>

          <template v-if="report.topic.actions.length">
            <div class="mb-1 mt-6 text-base font-semibold">Handlungsbedarf</div>
            <div
              v-for="(action, index) in report.topic.actions"
              :key="index"
              class="mb-2 pl-2"
              :style="{ borderLeft: `4px solid ${action.severity === 'negative' ? '#ef4444' : '#eab308'}` }"
            >
              <div class="font-medium">{{ action.count }} · {{ action.title }}</div>
              <div class="text-xs text-muted-foreground">{{ action.text }}</div>
            </div>
          </template>

          <div class="mb-1 mt-6 text-base font-semibold">{{ report.topic.table_title }}</div>
          <div class="overflow-auto rounded-md border">
            <table class="w-full text-sm">
            <thead class="bg-muted/60 text-xs text-muted-foreground">
              <tr>
                <th v-for="header in report.topic.headers" :key="header" class="px-3 py-2 text-left font-medium">
                  {{ header }}
                </th>
              </tr>
            </thead>
            <tbody class="divide-y">
              <tr v-if="!report.topic.rows.length">
                <td :colspan="report.topic.headers.length" class="px-3 py-6 text-center text-muted-foreground">
                  {{ report.topic.empty_message }}
                </td>
              </tr>
              <tr v-for="(row, index) in report.topic.rows" :key="index">
                <td v-for="(cell, column) in row" :key="column" class="px-3 py-2">{{ cell }}</td>
              </tr>
            </tbody>
          </table>
          </div>

          <ul v-if="report.topic.notes.length" class="mt-2 text-xs text-muted-foreground">
            <li v-for="(note, index) in report.topic.notes" :key="index">{{ note }}</li>
          </ul>
        </template>

        <div v-if="report.agents?.length" class="mb-1 mt-6 text-base font-semibold">Agents</div>
        <div v-if="report.agents?.length" class="overflow-auto rounded-md border">
          <table class="w-full text-sm">
          <thead class="bg-muted/60 text-xs text-muted-foreground">
            <tr>
              <th class="px-3 py-2 text-left font-medium">Hostname</th>
              <th class="px-3 py-2 text-left font-medium">Site</th>
              <th class="px-3 py-2 text-left font-medium">Status</th>
              <th class="px-3 py-2 text-left font-medium">OS</th>
              <th class="px-3 py-2 text-left font-medium">Zuletzt gesehen</th>
              <th class="px-3 py-2 text-right font-medium">Patches offen</th>
              <th class="px-3 py-2 text-right font-medium">Checks fehlgeschlagen</th>
              <th class="px-3 py-2 text-right font-medium">Alerts</th>
            </tr>
          </thead>
          <tbody class="divide-y">
            <tr v-for="agent in report.agents" :key="agent.hostname">
              <td class="px-3 py-2">{{ agent.hostname }}</td>
              <td class="px-3 py-2">{{ agent.site }}</td>
              <td class="px-3 py-2">
                <span :class="statusClass(agent.status)">{{ agent.status }}</span>
              </td>
              <td class="px-3 py-2">{{ agent.operating_system }}</td>
              <td class="px-3 py-2">{{ formatDate(agent.last_seen) }}</td>
              <td class="px-3 py-2 text-right tabular-nums">{{ agent.patches.pending }}</td>
              <td class="px-3 py-2 text-right tabular-nums">
                <span :class="agent.checks.failing > 0 ? 'text-destructive' : ''">{{
                  agent.checks.failing
                }}</span>
              </td>
              <td class="px-3 py-2 text-right tabular-nums">
                <span :class="agent.open_alerts > 0 ? 'text-destructive' : ''">{{
                  agent.open_alerts
                }}</span>
              </td>
            </tr>
          </tbody>
        </table>
          </div>

        <template v-if="report.alerts?.length">
          <div class="mb-1 mt-6 text-base font-semibold">Offene Alerts</div>
          <div class="overflow-auto rounded-md border">
            <table class="w-full text-sm">
            <thead class="bg-muted/60 text-xs text-muted-foreground">
              <tr>
                <th class="px-3 py-2 text-left font-medium">Zeit</th>
                <th class="px-3 py-2 text-left font-medium">Host</th>
                <th class="px-3 py-2 text-left font-medium">Schwere</th>
                <th class="px-3 py-2 text-left font-medium">Meldung</th>
              </tr>
            </thead>
            <tbody class="divide-y">
              <tr v-for="(alert, idx) in report.alerts" :key="idx">
                <td class="px-3 py-2">{{ formatDate(alert.alert_time) }}</td>
                <td class="px-3 py-2">{{ alert.hostname }}</td>
                <td class="px-3 py-2">
                  <span :class="statusClass(alert.severity)">{{
                    alert.severity
                  }}</span>
                </td>
                <td class="px-3 py-2">{{ alert.message }}</td>
              </tr>
            </tbody>
          </table>
          </div>
        </template>
      </CardFooter>
    </Card>
  </q-dialog>
</template>

<script setup lang="ts">
import { ref, computed, onMounted } from "vue";
import { Download, Printer, X } from "lucide-vue-next";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useDialogPluginComponent } from "quasar";
import { useClientDropdown } from "@/composables/clients";
import { fetchClientHealthReport } from "@/api/qdtReports";
import { csvContent, reportQueryParams, reportTemplates } from "@/utils/qdtReports";
import { notifyError } from "@/utils/notify";
import { useConfigStore } from "@/stores";
import Card from "@/components/ui/Card.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";
import Input from "@/components/ui/Input.vue";
import Select from "@/components/ui/Select.vue";

const props = defineProps<{ clientId?: number }>();

defineEmits([...useDialogPluginComponent.emits]);
const { dialogRef, onDialogHide } = useDialogPluginComponent();
const formatDate = computed(() => useConfigStore().formatDate);

interface ReportTopic {
  table_title: string;
  headers: string[];
  rows: unknown[][];
  metrics: { key: string; label: string; value: number }[];
  notes: string[];
  actions: { count: number; title: string; text: string; severity: string }[];
  empty_message: string;
}

interface ClientHealthReportData {
  client: { id: number; name: string };
  generated_at: string;
  patch_lookback_days: number;
  summary: Record<string, number>;
  agents?: Record<string, unknown>[];
  alerts?: Record<string, unknown>[];
  topic?: ReportTopic;
}

const { client, clientOptions, getClientOptions } = useClientDropdown(true);

const report = ref<ClientHealthReportData | null>(null);
const loading = ref(false);
const template = ref("health");
const monitoringType = ref("all");
const rpoHours = ref(24);
const ramBelowGb = ref(8);
const diskFreeBelowPercent = ref(10);
const softwareQuery = ref("");
const patchDays = ref(30);

const templateOptions = reportTemplates.map((entry) => ({ label: entry.label, value: entry.value }));
const monitoringOptions = [
  { label: "Alle", value: "all" },
  { label: "Server", value: "server" },
  { label: "Arbeitsplätze", value: "workstation" },
];
const templateLabel = computed(
  () => reportTemplates.find((entry) => entry.value === template.value)?.label ?? "Bericht",
);
const templateDescription = computed(
  () => reportTemplates.find((entry) => entry.value === template.value)?.description ?? "",
);
const showPatchWindow = computed(
  () => !["reboots", "offline", "backup", "printers"].includes(template.value),
);

function statusClass(value: string) {
  if (["offline", "overdue", "error"].includes(value)) return "text-destructive";
  if (["warning"].includes(value)) return "text-amber-600";
  return "text-emerald-600";
}

async function generate() {
  if (!client.value) return;
  loading.value = true;
  report.value = null;
  try {
    report.value = await fetchClientHealthReport(
      client.value,
      reportQueryParams(template.value, {
        monitoring_type: monitoringType.value,
        rpo_hours: rpoHours.value,
        ram_below_gb: ramBelowGb.value,
        disk_free_below_percent: diskFreeBelowPercent.value,
        software_query: softwareQuery.value,
        patch_days: patchDays.value,
      }),
    );
  } catch (e) {
    notifyError("Report konnte nicht erzeugt werden.");
    console.error(e);
  }
  loading.value = false;
}

function print() {
  window.print();
}

function exportCsv() {
  const topic = report.value?.topic;
  if (!topic) return;
  const name = `${report.value?.client.name ?? "bericht"}-${template.value}`.replace(/[^A-Za-z0-9_-]+/g, "-");
  const url = URL.createObjectURL(
    new Blob([csvContent(topic.headers, topic.rows as unknown[][])], { type: "text/csv;charset=utf-8" }),
  );
  const link = document.createElement("a");
  link.href = url;
  link.download = `${name}.csv`;
  link.click();
  URL.revokeObjectURL(url);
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
