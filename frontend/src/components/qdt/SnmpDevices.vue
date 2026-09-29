<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide" maximized>
    <Card class="q-dialog-plugin">
      <q-bar>
        <span>QDT · SNMP-Geräte</span>
        <q-space />
        <q-input
          dense
          filled
          dark
          clearable
          debounce="300"
          style="min-width: 200px"
          v-model="search"
          placeholder="Suche Name, IP, Modell"
          class="q-mr-sm"
        />
        <q-select
          dense
          filled
          dark
          clearable
          emit-value
          map-options
          style="min-width: 130px"
          v-model="typeFilter"
          :options="typeOptions"
          label="Typ"
          class="q-mr-sm"
        />
        <q-select
          dense
          filled
          dark
          clearable
          emit-value
          map-options
          style="min-width: 130px"
          v-model="statusFilter"
          :options="statusOptions"
          label="Status"
          class="q-mr-sm"
        />
        <q-select
          dense
          filled
          dark
          clearable
          emit-value
          map-options
          style="min-width: 200px"
          v-model="client"
          :options="clientOptions"
          label="Kunde"
          class="q-mr-sm"
          @update:model-value="load"
        />
        <UiButton variant="ghost" class="q-mr-sm" @click="openForm()"><Plus class="h-4 w-4" />Gerät hinzufügen</UiButton>
        <UiButton variant="ghost" class="q-mr-sm" @click="openScan"><Radar class="h-4 w-4" />Netzwerk scannen</UiButton>
        <Tooltip :content="&quot;Neu laden&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="refresh" class="q-mr-sm" @click="load"><RefreshCw class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
        <UiButton variant="ghost" size="icon" aria-label="close" @click="onDialogHide"><X class="h-4 w-4" /></UiButton>
      </q-bar>

      <q-linear-progress v-if="loading" indeterminate color="primary" />

      <CardHeader v-if="!loading && !devices.length" class="text-center text-grey-6">
        Noch keine SNMP-Geräte angelegt.
      </CardHeader>

      <CardFooter v-else  class="row q-col-gutter-md">
        <div :class="selected ? 'col-12 col-md-6' : 'col-12'">
          <q-markup-table dense flat bordered>
            <thead>
              <tr>
                <th class="text-left">Status</th>
                <th class="text-left">Alarme</th>
                <th class="text-left">Name</th>
                <th class="text-left">Typ</th>
                <th class="text-left">Adresse</th>
                <th class="text-left">Füllstände</th>
                <th class="text-left">Kunde / Standort</th>
                <th class="text-left">Modell</th>
                <th class="text-left">Zuletzt gesehen</th>
                <th></th>
              </tr>
            </thead>
            <tbody>
              <tr v-if="!filteredDevices.length">
                <td colspan="10" class="text-center text-grey-6">
                  Keine Geräte für diesen Filter.
                </td>
              </tr>
              <tr
                v-for="device in filteredDevices"
                :key="device.id"
                class="cursor-pointer"
                :class="{ 'bg-blue-1': selected && selected.id === device.id }"
                @click="select(device)"
              >
                <td class="text-left">
                  <Tooltip :content="(device.last_error || device.status)">
                    <template #trigger>
                    <component :is="statusIcon(device)" class="h-4 w-4" />
                    </template>
                  </Tooltip>
                </td>
                <td class="text-left">
                  <component :is="worstSeverity(device) === 'error' ? 'error' : 'warning'" class="h-4 w-4" v-if="deviceAlerts(device).length" />
                </td>
                <td class="text-left">
                  {{ device.name }}
                  <PauseCircle class="h-3 w-3 q-ml-xs" v-if="!device.enabled" />
                </td>
                <td class="text-left">{{ typeLabel(device.device_type) }}</td>
                <td class="text-left">{{ device.ip }}:{{ device.port }}</td>
                <td class="text-left">
                  <div v-if="supplyBars(device).length" class="row q-gutter-xs no-wrap">
                    <Tooltip :content="&quot;{{ bar.label }}: {{ bar.value }} %&quot;">
                      <template #trigger>
                      <div v-for="bar in supplyBars(device)" :key="bar.metric">
                        <q-linear-progress
                          rounded
                          size="8px"
                          style="width: 42px"
                          :value="bar.value / 100"
                          :color="bar.color"
                          :track-color="$q.dark.isActive ? 'grey-9' : 'grey-3'"
                        />
                      </div>
                      </template>
                    </Tooltip>
                  </div>
                  <span v-else class="text-grey-5">–</span>
                </td>
                <td class="text-left">{{ device.client_name }} / {{ device.site_name }}</td>
                <td class="text-left">{{ truncate(device.model_name) }}</td>
                <td class="text-left">
                  {{ device.last_seen ? formatDate(device.last_seen) : "–" }}
                </td>
                <td class="text-right">
                  <UiButton variant="ghost" size="icon" aria-label="edit" @click.stop="openForm(device)"><Pencil class="h-4 w-4" /></UiButton>
                  <UiButton variant="ghost" size="icon" aria-label="delete" @click.stop="remove(device)"><Trash2 class="h-4 w-4" /></UiButton>
                </td>
              </tr>
            </tbody>
          </q-markup-table>
        </div>

        <div v-if="selected" class="col-12 col-md-6">
          <q-banner
            v-if="probeStatus && !probeStatus.task"
            dense
            class="bg-warning text-white q-mb-md"
          >
            Für diesen Standort ist noch kein Poller eingerichtet — es kommen keine
            Messwerte an.
            <template #action>
              <UiButton variant="ghost" :loading="provisioning" @click="provision">Jetzt einrichten</UiButton>
            </template>
          </q-banner>

          <Card flat bordered>
            <CardHeader>
              <div class="text-subtitle1">{{ selected.name }}</div>
              <div class="text-caption text-grey-7">
                {{ selected.model_name || "Modell unbekannt" }}
                <span v-if="selected.serial"> · S/N {{ selected.serial }}</span>
              </div>
              <div v-if="probeStatus?.task" class="text-caption text-grey-7">
                Poller läuft auf {{ probeStatus.task.agent }}
                <span v-if="!probeStatus.task.enabled">(deaktiviert)</span>
              </div>
              <div v-if="selected.last_error" class="text-caption text-negative q-mt-xs">
                Letzter Fehler: {{ selected.last_error }}
              </div>
            </CardHeader>

            <q-separator />

            <CardContent v-if="!metrics.length" class="text-grey-6">
              Noch keine Messwerte. Der Probe-Agent muss das Gerät erst abfragen.
            </CardContent>

            <template v-else>
              <SnmpPrinterPanel
                v-if="selected.device_type === 'printer'"
                :readings="readings"
              />
              <SnmpUpsPanel
                v-else-if="selected.device_type === 'ups'"
                :readings="readings"
              />
              <SnmpGenericPanel v-else :readings="readings" />
              <q-separator />
              <CardContent class="row items-center q-gutter-sm">
                <q-select
                  outlined
                  dense
                  emit-value
                  map-options
                  style="min-width: 180px"
                  v-model="metric"
                  :options="metrics"
                  label="Messwert"
                />
                <q-select
                  outlined
                  dense
                  emit-value
                  map-options
                  style="min-width: 140px"
                  v-model="days"
                  :options="dayOptions"
                  label="Zeitraum"
                  @update:model-value="loadReadings"
                />
                <div class="text-h6 q-ml-md">{{ latestValue }}</div>
              </CardContent>

              <LineChart
                :series="series"
                :name="metric"
                :height="260"
              />

              <template v-if="selected.device_type === 'printer'">
                <q-separator />
                <q-expansion-item
                  dense
                  icon="receipt_long"
                  label="Seiten pro Monat"
                  @before-show="loadCounters"
                >
                  <CardFooter>
                    <div v-if="!counters.length" class="text-grey-6">
                      Noch keine Zählerstände.
                    </div>
                    <template v-else>
                      <q-markup-table dense flat bordered>
                        <thead>
                          <tr>
                            <th class="text-left">Monat</th>
                            <th class="text-right">Zählerstand</th>
                            <th class="text-right">Seiten</th>
                          </tr>
                        </thead>
                        <tbody>
                          <tr v-for="row in counters" :key="row.month">
                            <td>{{ row.month }}</td>
                            <td class="text-right">
                              {{ row.counter.toLocaleString("de-DE") }}
                            </td>
                            <td class="text-right">
                              <span v-if="row.reset" class="text-warning">
                                Zähler zurückgesetzt
                              </span>
                              <span v-else-if="row.pages !== null">
                                {{ row.pages.toLocaleString("de-DE") }}
                              </span>
                              <span v-else class="text-grey-5">–</span>
                            </td>
                          </tr>
                        </tbody>
                      </q-markup-table>
                      <UiButton variant="ghost" class="q-mt-sm" @click="exportCounters"><Download class="h-4 w-4" />CSV exportieren</UiButton>
                    </template>
                  </CardFooter>
                </q-expansion-item>
              </template>
            </template>
          </Card>
        </div>
      </CardFooter>
    </Card>
  </q-dialog>
</template>

<script setup>
import { ref, computed, onMounted } from "vue";
import { useDialogPluginComponent, useQuasar } from "quasar";
import { useClientDropdown } from "@/composables/clients";
import {
  fetchSnmpDevices,
  fetchSnmpReadings,
  fetchSnmpLatest,
  fetchSnmpAlerts,
  fetchSnmpCounters,
  fetchProbeStatus,
  provisionProbe,
  removeSnmpDevice,
} from "@/api/qdtSnmp";
import { supplyEntries } from "@/components/qdt/supplyColors";
import { notifyError, notifySuccess } from "@/utils/notify";
import SnmpDeviceForm from "@/components/qdt/SnmpDeviceForm.vue";
import SnmpPrinterPanel from "@/components/qdt/SnmpPrinterPanel.vue";
import SnmpUpsPanel from "@/components/qdt/SnmpUpsPanel.vue";
import SnmpGenericPanel from "@/components/qdt/SnmpGenericPanel.vue";
import SnmpScanDialog from "@/components/qdt/SnmpScanDialog.vue";
import LineChart from "@/components/ui/LineChart.vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useConfigStore } from "@/stores";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import { PauseCircle } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

defineEmits([...useDialogPluginComponent.emits]);
const { dialogRef, onDialogHide } = useDialogPluginComponent();

const $q = useQuasar();
const formatDate = computed(() => useConfigStore().formatDate);

const { client, clientOptions, getClientOptions } = useClientDropdown();

const TYPE_LABELS = {
  printer: "Drucker",
  ups: "USV",
  switch: "Switch",
  firewall: "Firewall",
  nas: "NAS",
  other: "Sonstiges",
};

const statusOptions = [
  { value: "online", label: "Online" },
  { value: "offline", label: "Offline" },
  { value: "pending", label: "Ausstehend" },
  { value: "disabled", label: "Deaktiviert" },
];

const devices = ref([]);
const latest = ref({});
const alerts = ref([]);
const loading = ref(false);
const selected = ref(null);
const readings = ref([]);
const metric = ref(null);
const days = ref(7);

const search = ref("");
const typeFilter = ref(null);
const statusFilter = ref(null);

const probeStatus = ref(null);
const provisioning = ref(false);
const counters = ref([]);

const dayOptions = [
  { value: 1, label: "24 Stunden" },
  { value: 7, label: "7 Tage" },
  { value: 30, label: "30 Tage" },
  { value: 90, label: "90 Tage" },
];

const typeOptions = computed(() =>
  Object.entries(TYPE_LABELS).map(([value, label]) => ({ value, label })),
);

const filteredDevices = computed(() =>
  devices.value.filter((d) => {
    if (typeFilter.value && d.device_type !== typeFilter.value) return false;
    if (statusFilter.value === "disabled" && d.enabled) return false;
    if (
      statusFilter.value &&
      statusFilter.value !== "disabled" &&
      (!d.enabled || d.status !== statusFilter.value)
    )
      return false;
    if (search.value) {
      const hay =
        `${d.name} ${d.ip} ${d.model_name ?? ""} ${d.client_name} ${d.site_name}`.toLowerCase();
      if (!hay.includes(search.value.toLowerCase())) return false;
    }
    return true;
  }),
);

// /latest/ comes over the wire as json, so the device keys are strings
function supplyBars(device) {
  return supplyEntries(latest.value[String(device.id)]);
}

function deviceAlerts(device) {
  return alerts.value.filter((a) => a.device === device.id);
}

function worstSeverity(device) {
  return deviceAlerts(device).some((a) => a.severity === "error")
    ? "error"
    : "warning";
}

const metrics = computed(() => [...new Set(readings.value.map((r) => r.metric))]);

const series = computed(() =>
  readings.value
    .filter((r) => r.metric === metric.value)
    .map((r) => ({ x: new Date(r.timestamp).getTime(), y: r.value }))
    .sort((a, b) => a.x - b.x),
);

const latestValue = computed(() => {
  const points = series.value;
  return points.length ? points[points.length - 1].y : "–";
});

function typeLabel(value) {
  return TYPE_LABELS[value] ?? value;
}

function truncate(text) {
  if (!text) return "–";
  return text.length > 40 ? `${text.slice(0, 40)}…` : text;
}

function statusIcon(device) {
  if (!device.enabled) return "pause_circle";
  return device.status === "online" ? "check_circle" : "cancel";
}

async function load() {
  loading.value = true;
  try {
    const params = client.value ? { client: client.value } : {};
    [devices.value, latest.value, alerts.value] = await Promise.all([
      fetchSnmpDevices(params),
      fetchSnmpLatest(params),
      fetchSnmpAlerts(),
    ]);
    // keep the detail pane in sync with the refreshed row
    if (selected.value) {
      selected.value = devices.value.find((d) => d.id === selected.value.id) ?? null;
    }
  } catch (e) {
    notifyError("Geräte konnten nicht geladen werden");
    console.error(e);
  }
  loading.value = false;
}

async function loadReadings() {
  if (!selected.value) return;
  try {
    readings.value = await fetchSnmpReadings(selected.value.id, { days: days.value });
    if (!metrics.value.includes(metric.value)) metric.value = metrics.value[0] ?? null;
  } catch (e) {
    notifyError("Messwerte konnten nicht geladen werden");
    console.error(e);
  }
}

async function loadProbeStatus() {
  probeStatus.value = null;
  if (!selected.value) return;
  try {
    probeStatus.value = await fetchProbeStatus(selected.value.site);
  } catch (e) {
    console.error(e);
  }
}

async function provision() {
  if (!selected.value) return;
  provisioning.value = true;
  try {
    probeStatus.value = await provisionProbe(selected.value.site);
    notifySuccess(
      probeStatus.value.task
        ? `Poller eingerichtet auf ${probeStatus.value.task.agent}`
        : "Poller eingerichtet",
    );
  } catch (e) {
    notifyError("Einrichtung fehlgeschlagen");
    console.error(e);
  }
  provisioning.value = false;
}

function select(device) {
  selected.value = selected.value?.id === device.id ? null : device;
  readings.value = [];
  metric.value = null;
  counters.value = [];
  if (selected.value) {
    loadReadings();
    loadProbeStatus();
  } else {
    probeStatus.value = null;
  }
}

async function loadCounters() {
  if (!selected.value) return;
  try {
    counters.value = await fetchSnmpCounters(selected.value.id, { months: 12 });
  } catch (e) {
    notifyError("Zählerstände konnten nicht geladen werden");
    console.error(e);
  }
}

function exportCounters() {
  const rows = [
    "Monat;Zählerstand;Seiten",
    ...counters.value.map(
      (r) =>
        `${r.month};${r.counter};${r.pages ?? (r.reset ? "Zähler zurückgesetzt" : "")}`,
    ),
  ];
  const blob = new Blob([rows.join("\n")], { type: "text/csv;charset=utf-8" });
  const link = document.createElement("a");
  link.href = URL.createObjectURL(blob);
  link.download = `zaehler-${selected.value.name}.csv`;
  link.click();
  URL.revokeObjectURL(link.href);
}

function openScan() {
  $q.dialog({ component: SnmpScanDialog }).onOk(({ site, ip, sys_descr }) => {
    // straight into the form, and let discovery fill the metric_map right away
    openForm(null, { site, ip, name: (sys_descr || "").slice(0, 120) }, true);
  });
}

function openForm(device, prefill = null, autoDiscover = false) {
  $q.dialog({
    component: SnmpDeviceForm,
    componentProps: { device, prefill, autoDiscover },
  }).onOk(load);
}

function remove(device) {
  $q.dialog({
    title: "Gerät löschen",
    message: `${device.name} und alle zugehörigen Messwerte löschen?`,
    cancel: true,
    ok: { label: "Löschen", color: "negative", flat: true },
  }).onOk(async () => {
    try {
      await removeSnmpDevice(device.id);
      notifySuccess("Gerät gelöscht");
      if (selected.value?.id === device.id) selected.value = null;
      load();
    } catch (e) {
      notifyError("Löschen fehlgeschlagen");
      console.error(e);
    }
  });
}

onMounted(() => {
  getClientOptions();
  load();
});
</script>
