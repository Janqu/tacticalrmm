<template>
  <q-dialog ref="dialogRef" maximized @hide="onDialogHide">
    <Card>
      <div class="flex items-center gap-2 px-4 py-2 min-h-10 text-sm bg-transparent text-foreground">
        <Send class="h-4 w-4" />
        <span class="text-base font-semibold tracking-tight">
          QDT Reports · E-Mail-Versand
        </span>
        <div class="flex-1 min-w-0" />
        <UiButton
          variant="ghost"
          size="icon"
          aria-label="Versandpläne schließen"
          @click="onDialogCancel"
        >
          <X class="h-4 w-4" />
        </UiButton>
      </div>

      <CardContent class="space-y-6">
        <div>
          <h1 class="text-xl font-semibold tracking-tight">
            Meine Versandpläne
          </h1>
          <p class="text-sm text-muted-foreground">
            Aktuelle Berichtsdaten als HTML-Anhang über den eingerichteten
            SMTP-Server versenden.
          </p>
        </div>

        <div
          v-if="error"
          class="rounded-md border border-destructive/50 bg-destructive/10 p-3 text-sm text-destructive"
          role="alert"
        >
          {{ error }}
        </div>

          <!-- Toolbar -->       <div class="flex flex-wrap items-center gap-2">
          <UiButton variant="outline" size="sm" :disabled="busy" @click="load">
            <RefreshCw class="h-4 w-4" /> Aktualisieren
          </UiButton>
          <UiButton
            v-if="canManage"
            variant="brand"
            size="sm"
            :disabled="busy || !configuration?.client_id || !configuration?.sections?.length"
            @click="edit()"
          >
            <Plus class="h-4 w-4" /> Aktuelle Berichtsauswahl planen
          </UiButton>
        </div>

        <p v-if="!configuration?.client_id" class="text-xs text-muted-foreground">
          Für einen neuen Versandplan zuerst im Bericht einen Kunden auswählen.
        </p>

          <!-- Plans table -->       <Card>
          <CardContent class="p-0">
            <table class="w-full text-sm">
              <thead class="bg-muted/50 text-xs uppercase tracking-wider text-muted-foreground">
                <tr>
                  <th class="px-3 py-2 text-left font-medium">Bericht</th>
                  <th class="px-3 py-2 text-left font-medium">Empfänger</th>
                  <th class="px-3 py-2 text-left font-medium">Zeitplan</th>
                  <th class="px-3 py-2 text-left font-medium">Nächster Versand</th>
                  <th class="px-3 py-2 text-left font-medium">Zuletzt</th>
                  <th class="px-3 py-2 text-left font-medium">Status</th>
                  <th class="px-3 py-2 text-center font-medium">Matrix</th>
                  <th class="px-3 py-2 text-right font-medium">Aktionen</th>
                </tr>
              </thead>
              <tbody class="divide-y divide-border">
                <tr v-if="loading && rows.length === 0">
                  <td colspan="8" class="px-3 py-8 text-center text-sm text-muted-foreground">
                    <Loader2 class="mx-auto mb-2 h-5 w-5 animate-spin" />
                    Wird geladen…
                  </td>
                </tr>
                <tr v-else-if="!rows.length">
                  <td colspan="8" class="px-3 py-8 text-center text-sm text-muted-foreground">
                    Noch keine Versandpläne vorhanden.
                  </td>
                </tr>
                <tr v-for="row in rows" :key="row.id" class="hover:bg-muted/30">
                  <td class="px-3 py-2 font-medium">{{ row.name }}</td>
                  <td class="px-3 py-2 text-xs">{{ row.recipients.join(", ") }}</td>
                  <td class="px-3 py-2">
                    <span class="font-mono text-xs">
                      {{ frequencyLabel(row.frequency) }} {{ row.run_time }} · {{ row.timezone }}
                    </span>
                  </td>
                  <td class="px-3 py-2 font-mono text-xs">
                    {{ row.enabled ? formatDate(row.next_run_at) : "Pausiert" }}
                  </td>
                  <td class="px-3 py-2 font-mono text-xs">{{ formatDate(row.last_sent_at) }}</td>
                  <td class="px-3 py-2">
                    <Badge
                      v-if="row.last_status === 'sent'"
                      variant="success"
                    >
                      {{ statusLabel(row) }}
                    </Badge>
                    <Badge
                      v-else-if="row.last_status === 'failed' || row.last_status === 'blocked'"
                      variant="destructive"
                    >
                      {{ statusLabel(row) }}
                    </Badge>
                    <Badge v-else variant="outline">
                      {{ statusLabel(row) }}
                    </Badge>
                  </td>
                  <td class="px-3 py-2 text-center">
                    <Badge
                      v-if="row.matrix_channels?.length"
                      variant="info"
                      class="font-mono"
                    >
                      {{ row.matrix_channels.length }}
                    </Badge>
                    <span v-else class="text-muted-foreground">—</span>
                  </td>
                  <td class="px-3 py-2">
                    <div v-if="canManage" class="flex items-center justify-end gap-1">
                      <Button
                        variant="ghost"
                        size="icon"
                        :aria-label="`${row.name} bearbeiten`"
                        :disabled="busy"
                        @click="edit(row)"
                      >
                        <Pencil class="h-4 w-4" />
                      </Button>
                      <Button
                        variant="ghost"
                        size="icon"
                        :aria-label="`${row.name} löschen`"
                        :disabled="busy"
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

          <!-- Edit form -->       <Card v-if="form" class="mt-4">
          <CardHeader>
            <CardTitle>{{ form.id ? "Versandplan bearbeiten" : "Neuer Versandplan" }}</CardTitle>
            <CardDescription>
              Vorlage: {{ templateLabel(form.configuration.template) }} · Kunde:
              {{ clientLabel(form.configuration.client_id) }} ·
              {{
                form.configuration.site_id
                  ? "Einzelner Standort"
                  : "Alle zugänglichen Standorte des Kunden"
              }}
              <template v-if="form.configuration.template === 'low_ram'">
                · RAM unter {{ form.configuration.ram_below_gb ?? 8 }} GB
              </template>
              <template v-else-if="form.configuration.template === 'low_disk'">
                · Freier Speicher unter
                {{ form.configuration.disk_free_below_percent ?? 10 }} %
              </template>
              <template v-else-if="form.configuration.template === 'backup'">
                · RPO-Ziel {{ form.configuration.rpo_hours ?? 24 }} Stunden
              </template>
              <template v-else-if="form.configuration.template === 'software'">
                · Softwarefilter:
                {{ form.configuration.software_query || "Alle Programme" }}
              </template>
              <template
                v-else-if="!['reboots', 'offline', 'backup'].includes(form.configuration.template)"
              >
                · {{ form.configuration.patch_days }} Tage Patch-Zeitraum
              </template>
              . Neue Pläne übernehmen die aktuelle Berichtsauswahl.
            </CardDescription>
          </CardHeader>
          <CardContent class="space-y-4">
            <div class="grid grid-cols-12 gap-2">
              <div class="col-span-12 md:col-span-6 space-y-1.5">
                <UiLabel for="dlv-name">Name / E-Mail-Betreff</UiLabel>
                <UiInput id="dlv-name" v-model="form.name" maxlength="120" required />
              </div>
              <div class="col-span-12 md:col-span-6 space-y-1.5">
                <UiLabel for="dlv-recipients">Empfänger, durch Komma getrennt</UiLabel>
                <UiInput
                  id="dlv-recipients"
                  v-model="recipients"
                  placeholder="ops@example.com, noc@example.com"
                />
                <p class="text-xs text-muted-foreground">
                  Maximal 20 E-Mail-Adressen. Alle Empfänger sehen die Adressliste.
                </p>
              </div>
              <div class="col-span-12">
                <MatrixChannelSelect v-model="form.matrix_channels" />
                <p class="mt-1 text-xs text-muted-foreground">
                  Zusätzlich zur E-Mail: kurze Erfolgs-/Fehlermeldung im Matrix-Kanal,
                  der Bericht selbst geht nur per E-Mail raus.
                </p>
              </div>
              <div class="col-span-12 md:col-span-4 space-y-1.5">
                <UiLabel>Häufigkeit</UiLabel>
                <tactical-dropdown
                  v-model="form.frequency"
                  :options="frequencies"
                  outlined
                  map-options
                />
              </div>
              <div class="col-span-12 md:col-span-4 space-y-1.5">
                <UiLabel for="dlv-time">Uhrzeit</UiLabel>
                <UiInput id="dlv-time" v-model="form.run_time" type="time" required />
              </div>
              <div class="col-span-12 md:col-span-4 space-y-1.5">
                <UiLabel for="dlv-tz">Zeitzone</UiLabel>
                <UiInput
                  id="dlv-tz"
                  v-model="form.timezone"
                  placeholder="Europe/Berlin"
                  required
                />
              </div>
              <div
                v-if="form.frequency === 'weekly'"
                class="col-span-12 md:col-span-4 space-y-1.5"
              >
                <UiLabel>Wochentag</UiLabel>
                <tactical-dropdown
                  v-model="form.weekday"
                  :options="weekdays"
                  outlined
                  map-options
                />
              </div>
              <div
                v-if="form.frequency === 'monthly'"
                class="col-span-12 md:col-span-4 space-y-1.5"
              >
                <UiLabel for="dlv-monthday">Tag im Monat</UiLabel>
                <UiInput
                  id="dlv-monthday"
                  v-model.number="form.month_day"
                  type="number"
                  min="1"
                  max="31"
                />
              </div>
            </div>

            <label class="flex cursor-pointer items-center gap-3 rounded-md border border-border p-3">
              <input
                v-model="form.enabled"
                type="checkbox"
                class="h-4 w-4 rounded border-input text-brand focus:ring-2 focus:ring-ring focus:ring-offset-2"
              />
              <span class="text-sm font-medium">Versand aktiv</span>
            </label>

            <p class="text-xs text-muted-foreground">
              Fehlende Monatstage und bei der Zeitumstellung ausfallende Uhrzeiten
              werden übersprungen. Nach einer Unterbrechung wird höchstens ein
              verpasster Termin nachgeholt. Fehlgeschlagene Sendungen werden nicht
              automatisch wiederholt.
            </p>
          </CardContent>
          <CardFooter class="justify-end gap-2">
            <UiButton variant="ghost" type="button" :disabled="busy" @click="form = null">
              Abbrechen
            </UiButton>
            <UiButton variant="brand" type="button" :disabled="busy" @click="save">
              <Loader2 v-if="busy" class="h-4 w-4 animate-spin" />
              <span>Versandplan speichern</span>
            </UiButton>
          </CardFooter>
        </Card>
      </CardContent>
    </Card>
  </q-dialog>
</template>

<script setup lang="ts">
import { onMounted, ref } from "vue";
import { useDialogPluginComponent, useQuasar } from "quasar";
import axios from "axios";
import {
  Send,
  X,
  Plus,
  RefreshCw,
  Pencil,
  Trash2,
  Loader2,
} from "lucide-vue-next";
import Button from "@/components/ui/Button.vue";
import Card from "@/components/ui/Card.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import CardTitle from "@/components/ui/CardTitle.vue";
import CardDescription from "@/components/ui/CardDescription.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import Badge from "@/components/ui/Badge.vue";
import UiButton from "@/components/ui/Button.vue";
import UiInput from "@/components/ui/Input.vue";
import UiLabel from "@/components/ui/Label.vue";
import MatrixChannelSelect from "@/components/qdt/MatrixChannelSelect.vue";
import { reportTemplates } from "@/utils/qdtReports";

interface Plan {
  id?: number;
  name: string;
  configuration: Record<string, unknown>;
  enabled: boolean;
  matrix_channels?: number[];
  frequency: "daily" | "weekly" | "monthly";
  run_time: string;
  timezone: string;
  weekday?: number;
  month_day?: number;
  recipients: string[];
  next_run_at?: string;
  last_sent_at?: string;
  last_status?: string;
  last_error?: string;
}

const props = defineProps<{
  clients?: Array<{ id: number; name: string }>;
  canManage?: boolean;
  name?: string;
  configuration?: Record<string, unknown>;
}>();

defineEmits([...useDialogPluginComponent.emits]);
const { dialogRef, onDialogHide, onDialogCancel } = useDialogPluginComponent();
const $q = useQuasar();

const rows = ref<Plan[]>([]);
const loading = ref(false);
const busy = ref(false);
const error = ref("");
const form = ref<Plan | null>(null);
const recipients = ref("");

const frequencies = [
  { label: "Täglich", value: "daily" },
  { label: "Wöchentlich", value: "weekly" },
  { label: "Monatlich", value: "monthly" },
];

const weekdays = [
  "Montag",
  "Dienstag",
  "Mittwoch",
  "Donnerstag",
  "Freitag",
  "Samstag",
  "Sonntag",
].map((label, value) => ({ label, value }));

const statuses: Record<string, string> = {
  sending: "In Bearbeitung / Ergebnis ausstehend",
  sent: "An SMTP übergeben",
  failed: "Fehlgeschlagen",
  blocked: "Berechtigung fehlt",
};

function templateLabel(v?: string): string {
  return reportTemplates.find((t) => t.value === v)?.label ?? v ?? "";
}

function clientLabel(id?: number): string {
  return props.clients?.find((c) => c.id === id)?.name ?? "Nicht mehr zugänglich";
}

function frequencyLabel(value: string): string {
  return frequencies.find((f) => f.value === value)?.label ?? "";
}

function statusLabel(row: Plan): string {
  return row.last_error || statuses[row.last_status ?? ""] || "Noch nicht versendet";
}

function formatDate(value?: string): string {
  return value ? new Date(value).toLocaleString("de-DE") : "–";
}

async function load() {
  loading.value = true;
  error.value = "";
  try {
    rows.value = (await axios.get<Plan[]>("/qdt_reports/deliveries/")).data;
  } catch {
    error.value = "Versandpläne konnten nicht geladen werden.";
  } finally {
    loading.value = false;
  }
}

function edit(row?: Plan) {
  error.value = "";
  form.value = row
    ? JSON.parse(JSON.stringify(row))
    : ({
        name: props.name || templateLabel(props.configuration?.template as string),
        configuration: JSON.parse(JSON.stringify(props.configuration ?? {})),
        enabled: true,
        matrix_channels: [],
        frequency: "weekly",
        run_time: "08:00",
        timezone:
          Intl.DateTimeFormat().resolvedOptions().timeZone || "Europe/Berlin",
        weekday: 0,
        month_day: 1,
        recipients: [],
      } as Plan);
  recipients.value = row ? row.recipients.join(", ") : "";
}

async function save() {
  if (!form.value || busy.value) return;
  busy.value = true;
  error.value = "";
  const f = form.value;
  const payload = {
    name: f.name,
    configuration: f.configuration,
    enabled: f.enabled,
    matrix_channels: f.matrix_channels ?? [],
    frequency: f.frequency,
    run_time: f.run_time,
    timezone: f.timezone,
    weekday: f.weekday,
    month_day: f.month_day,
    recipients: recipients.value
      .split(/[,;\n]/)
      .map((v) => v.trim())
      .filter(Boolean),
  };
  try {
    if (f.id) {
      await axios.put(`/qdt_reports/deliveries/${f.id}/`, payload);
    } else {
      await axios.post("/qdt_reports/deliveries/", payload);
    }
    form.value = null;
    await load();
    $q.notify({ type: "positive", message: "Versandplan gespeichert." });
  } catch (e) {
    const data = (e as { response?: { data?: unknown } }).response?.data;
    error.value =
      "Speichern fehlgeschlagen. " +
      (data && typeof data === "object"
        ? JSON.stringify(data)
        : "Bitte erneut versuchen.");
  } finally {
    busy.value = false;
  }
}

function remove(plan: Plan) {
  if (!plan.id) return;
  $q.dialog({
    title: "Versandplan löschen?",
    message: plan.name,
    cancel: true,
    ok: { label: "Löschen", color: "negative" },
  }).onOk(async () => {
    busy.value = true;
    try {
      await axios.delete(`/qdt_reports/deliveries/${plan.id}/`);
      if (form.value?.id === plan.id) form.value = null;
      await load();
    } catch {
      error.value = "Versandplan konnte nicht gelöscht werden.";
    } finally {
      busy.value = false;
    }
  });
}

onMounted(load);
</script>