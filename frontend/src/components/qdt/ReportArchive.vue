<template>
  <q-dialog ref="dialogRef" maximized @hide="onDialogHide">
    <Card>
      <div class="flex items-center gap-2 px-4 py-2 min-h-10 text-sm bg-transparent text-foreground">
        <History class="h-4 w-4" />
        <span class="text-base font-semibold tracking-tight">
          QDT Reports · Archiv
        </span>
        <div class="flex-1 min-w-0" />
        <UiButton
          variant="ghost"
          size="icon"
          aria-label="Archiv schließen"
          @click="onDialogCancel"
        >
          <X class="h-4 w-4" />
        </UiButton>
      </div>

      <CardContent class="space-y-6">
          <!-- Header -->       <div>
          <h1 class="text-xl font-semibold tracking-tight">
            Meine Berichtsläufe
          </h1>
          <p class="text-sm text-muted-foreground">
            Gespeicherte Momentaufnahmen öffnen und zwei vergleichbare
            Erfassungen gegenüberstellen.
          </p>
        </div>

        <div
          v-if="error"
          class="flex items-start gap-2 rounded-md border border-destructive/50 bg-destructive/10 p-3 text-sm text-destructive"
          role="alert"
        >
          <AlertCircle class="mt-0.5 h-4 w-4 shrink-0" />
          <p>{{ error }}</p>
        </div>

          <!-- Toolbar -->       <div class="flex items-center justify-between gap-2">
          <UiButton variant="outline" size="sm" :disabled="loading" @click="load(1)">
            <RefreshCw class="h-4 w-4" /> Aktualisieren
          </UiButton>
          <span class="font-mono text-xs text-muted-foreground">
            {{ count }} gespeicherte Berichtsläufe
          </span>
        </div>

          <!-- Runs table -->       <Card>
          <CardContent class="p-0">
            <table class="w-full text-sm">
              <thead
                class="bg-muted/50 text-xs uppercase tracking-wider text-muted-foreground"
              >
                <tr>
                  <th class="px-3 py-2 text-left font-medium">Bericht</th>
                  <th class="px-3 py-2 text-left font-medium">Kunde</th>
                  <th class="px-3 py-2 text-left font-medium">Vorlage</th>
                  <th class="px-3 py-2 text-left font-medium">Archiviert</th>
                  <th class="px-3 py-2 text-right font-medium">Aktionen</th>
                </tr>
              </thead>
              <tbody class="divide-y divide-border">
                <tr v-if="loading && runs.length === 0">
                  <td colspan="5" class="px-3 py-8 text-center text-sm text-muted-foreground">
                    <Loader2 class="mx-auto mb-2 h-5 w-5 animate-spin" />
                    Wird geladen…
                  </td>
                </tr>
                <tr v-else-if="!runs.length">
                  <td colspan="5" class="px-3 py-8 text-center text-sm text-muted-foreground">
                    Noch keine Berichte archiviert.
                  </td>
                </tr>
                <tr
                  v-for="row in runs"
                  :key="row.id"
                  class="transition-colors hover:bg-muted/30"
                >
                  <td class="px-3 py-2">{{ row.name }}</td>
                  <td class="px-3 py-2">{{ row.client_name }}</td>
                  <td class="px-3 py-2">{{ templateLabel(row.configuration?.template) }}</td>
                  <td class="px-3 py-2 font-mono text-xs">{{ date(row.created_at) }}</td>
                  <td class="px-3 py-2">
                    <div class="flex items-center justify-end gap-1">
                      <Button variant="ghost" size="sm" :disabled="opening" @click="openRun(row)">
                        <Eye class="h-3.5 w-3.5" /> Öffnen
                      </Button>
                      <Button
                        v-if="canManage"
                        variant="ghost"
                        size="icon"
                        :aria-label="`${row.name} löschen`"
                        class="text-destructive hover:text-destructive"
                        @click="remove(row)"
                      >
                        <Trash2 class="h-4 w-4" />
                      </Button>
                    </div>
                  </td>
                </tr>
              </tbody>
            </table>
          </CardContent>
        </Card>

          <!-- Pagination -->       <div class="flex justify-center">
          <Pagination
            :page="pageNumber"
            :max="Math.max(1, Math.ceil(count / 25))"
            @update:page="(p) => load(p)"
          />
        </div>

        <Separator />

          <!-- Compare section -->       <div class="space-y-3">
          <h2 class="text-base font-semibold tracking-tight">
            Berichte vergleichen
          </h2>
          <p class="text-xs text-muted-foreground">
            Wähle zwei Berichte dieser Archivseite. Kunde, Vorlage, Standorte,
            Gerätetyp, Patch-Zeitraum und Themenfilter müssen übereinstimmen. Der
            Ausgangsbericht muss älter sein.
          </p>
        </div>

        <div class="grid grid-cols-12 items-end gap-2">
          <div class="col-span-12 md:col-span-5 space-y-1.5">
            <UiLabel>Älterer Ausgangsbericht</UiLabel>
            <tactical-dropdown
              v-model="baselineId"
              :options="runOptions"
              outlined
              map-options
            />
          </div>
          <div class="col-span-12 md:col-span-5 space-y-1.5">
            <UiLabel>Neuerer Bericht</UiLabel>
            <tactical-dropdown
              v-model="currentId"
              :options="runOptions"
              outlined
              map-options
            />
          </div>
          <div class="col-span-12 md:col-span-2">
            <UiButton
              variant="brand"
              size="sm"
              class="w-full"
              :disabled="
                !baselineId || !currentId || baselineId === currentId
              "
              @click="compare"
            >
              <Loader2 v-if="comparing" class="h-4 w-4 animate-spin" />
              <GitCompareArrows v-else class="h-4 w-4" />
              Vergleichen
            </UiButton>
          </div>
        </div>

        <div
          v-if="compareError"
          class="rounded-md border border-destructive/50 bg-destructive/10 p-3 text-sm text-destructive"
        >
          {{ compareError }}
        </div>

        <section v-if="comparison" class="space-y-4">
          <p class="text-sm">
            <strong>{{ date(comparison.baseline.created_at) }}</strong>
            →
            <strong>{{ date(comparison.current.created_at) }}</strong>
          </p>
          <Card>
            <CardContent class="p-0">
              <table class="w-full text-sm">
                <thead
                  class="bg-muted/50 text-xs uppercase tracking-wider text-muted-foreground"
                >
                  <tr>
                    <th class="px-3 py-2 text-left font-medium">Kennzahl</th>
                    <th class="px-3 py-2 text-right font-medium">Vorher</th>
                    <th class="px-3 py-2 text-right font-medium">Nachher</th>
                    <th class="px-3 py-2 text-right font-medium">Änderung</th>
                  </tr>
                </thead>
                <tbody class="divide-y divide-border">
                  <tr
                    v-for="row in comparison.metrics"
                    :key="row.key"
                    class="hover:bg-muted/30"
                  >
                    <td class="px-3 py-2">{{ metricLabels[row.key] || row.key }}</td>
                    <td class="px-3 py-2 text-right font-mono tabular-nums">
                      {{ row.before }}
                    </td>
                    <td class="px-3 py-2 text-right font-mono tabular-nums">
                      {{ row.after }}
                    </td>
                    <td
                      :class="[
                        'px-3 py-2 text-right font-mono tabular-nums font-medium',
                        row.delta > 0
                          ? 'text-emerald-600 dark:text-emerald-400'
                          : row.delta < 0
                            ? 'text-red-600 dark:text-red-400'
                            : 'text-muted-foreground',
                      ]"
                    >
                      {{ row.delta > 0 ? "+" : "" }}{{ row.delta }}
                    </td>
                  </tr>
                </tbody>
              </table>
            </CardContent>
          </Card>
          <p class="text-sm">
            Geräte hinzugekommen: {{ comparison.devices_added }} · Geräte
            entfallen: {{ comparison.devices_removed }}.
          </p>
          <p class="text-xs text-muted-foreground">
            Der Vergleich zeigt Unterschiede zwischen zwei Momentaufnahmen,
            keine Verfügbarkeit oder lückenlose Entwicklung im Zwischenzeitraum.
            Gerätewechsel können die Kennzahlen beeinflussen.
            Patchinstallationen beziehen sich jeweils auf das rollierende
            Zeitfenster.
          </p>
        </section>
      </CardContent>
    </Card>
  </q-dialog>
</template>

<script setup lang="ts">
import { computed, onMounted, onBeforeUnmount, ref, watch } from "vue";
import { useDialogPluginComponent, useQuasar } from "quasar";
import {
  History,
  X,
  AlertCircle,
  RefreshCw,
  Loader2,
  Eye,
  Trash2,
  GitCompareArrows,
} from "lucide-vue-next";

import Button from "@/components/ui/Button.vue";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import Separator from "@/components/ui/Separator.vue";
import UiLabel from "@/components/ui/Label.vue";
import Pagination from "@/components/ui/Pagination.vue";
import {
  fetchReportRuns,
  fetchReportRun,
  deleteReportRun,
  compareReportRuns,
} from "@/api/qdtReports";
import { reportTemplates } from "@/utils/qdtReports";
import ClientHealthReport from "./ClientHealthReport.vue";
import { useConfigStore } from "@/stores";

defineProps<{ canManage?: boolean }>();
defineEmits([...useDialogPluginComponent.emits]);
const { dialogRef, onDialogHide, onDialogCancel } = useDialogPluginComponent();
const $q = useQuasar();
const date = (value: string | number | Date) => useConfigStore().formatDate(value);

interface Run {
  id: number;
  name: string;
  client_name: string;
  configuration?: { template?: string };
  created_at: string;
}

interface ComparisonRow {
  key: string;
  before: number;
  after: number;
  delta: number;
}

interface Comparison {
  baseline: { created_at: string };
  current: { created_at: string };
  metrics: ComparisonRow[];
  devices_added: number;
  devices_removed: number;
}

const runs = ref<Run[]>([]);
const count = ref(0);
const pageNumber = ref(1);
const loading = ref(false);
const opening = ref(false);
const error = ref("");
const baselineId = ref<number | null>(null);
const currentId = ref<number | null>(null);
const comparison = ref<Comparison | null>(null);
const comparing = ref(false);
const compareError = ref("");

let comparisonVersion = 0;
let disposed = false;

const metricLabels: Record<string, string> = {
  software_installations: "Installationen (Treffer)",
  software_devices: "Geräte mit Softwaretreffern",
  backup: "Sicherungen und Wiederherstellungspunkte",
  low_ram: "Geräte unter RAM-Grenze",
  low_disk_devices: "Geräte mit knappem Speicher",
  low_disk_volumes: "Laufwerke unter Grenze",
  inventory_unknown: "Geräte mit fehlenden/ungültigen Daten",
  unreachable_devices: "Nicht erreichbare Geräte",
  total_agents: "Geräte",
  online: "Online",
  offline: "Offline",
  overdue: "Überfällig",
  patches_pending: "Freigegebene Patches offen",
  patches_missing: "Weitere fehlende Patches",
  patches_installed_recently: "Installierte Patches im Zeitfenster",
  checks_failing: "Fehlgeschlagene Checks",
  open_alerts: "Offene Alarme",
  needs_reboot: "Neustarts erforderlich",
};

function templateLabel(value?: string): string {
  return reportTemplates.find((t) => t.value === value)?.label ?? "";
}

const runOptions = computed(() =>
  runs.value.map((r) => ({
    label: `${r.name} · ${r.client_name} · ${date(r.created_at)}`,
    value: r.id,
  })),
);

watch([baselineId, currentId], () => {
  comparisonVersion++;
  comparison.value = null;
  compareError.value = "";
  comparing.value = false;
});

async function load(page: number) {
  loading.value = true;
  error.value = "";
  baselineId.value = null;
  currentId.value = null;
  comparison.value = null;
  try {
    const data = await fetchReportRuns(page);
    if (disposed) return;
    runs.value = data.results;
    count.value = data.count;
    pageNumber.value = page;
  } catch {
    error.value = "Archiv konnte nicht geladen werden. Bitte erneut versuchen.";
  } finally {
    loading.value = false;
  }
}

async function openRun(run: Run) {
  opening.value = true;
  error.value = "";
  try {
    const data = await fetchReportRun(run.id);
    if (!disposed)
      $q.dialog({
        component: ClientHealthReport,
        componentProps: { archivedRun: data },
      });
  } catch {
    error.value =
      "Bericht ist nicht mehr verfügbar oder nicht mehr für dich freigegeben.";
  } finally {
    opening.value = false;
  }
}

async function compare() {
  const version = ++comparisonVersion;
  comparing.value = true;
  compareError.value = "";
  comparison.value = null;
  try {
    const data = await compareReportRuns(currentId.value!, baselineId.value!);
    if (version === comparisonVersion && !disposed) comparison.value = data;
  } catch {
    if (version === comparisonVersion)
      compareError.value =
        "Vergleich nicht möglich. Bitte Reihenfolge, identische Filter und Zugriffsrechte prüfen.";
  } finally {
    if (version === comparisonVersion) comparing.value = false;
  }
}

function remove(run: Run) {
  $q.dialog({
    title: "Archivierten Bericht löschen?",
    message: `${run.name} vom ${date(run.created_at)}. Die gespeicherte Momentaufnahme wird dauerhaft entfernt.`,
    cancel: true,
    ok: { label: "Löschen", color: "negative" },
  }).onOk(async () => {
    try {
      await deleteReportRun(run.id);
      await load(
        Math.max(
          1,
          runs.value.length === 1 ? pageNumber.value - 1 : pageNumber.value,
        ),
      );
    } catch {
      error.value = "Bericht konnte nicht gelöscht werden.";
    }
  });
}

onMounted(() => load(1));
onBeforeUnmount(() => {
  disposed = true;
  comparisonVersion++;
});
</script>