<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card class="q-dialog-plugin" style="min-width: 680px">
      <q-bar>
        <span>{{ device ? "Gerät bearbeiten" : "Gerät hinzufügen" }}</span>
        <q-space />
        <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
      </q-bar>

      <q-form @submit.prevent="submit">
        <CardHeader class="q-gutter-sm">
          <q-select
            outlined
            dense
            emit-value
            map-options
            v-model="form.site"
            :options="siteOptions"
            label="Standort"
            :rules="[(val) => !!val || 'Standort ist erforderlich']"
          />
          <label class="space-y-1 text-sm">
            <span>Name</span>
            <Input v-model="form.name" required />
          </label>
          <label class="space-y-1 text-sm">
            <span>Typ</span>
            <Select v-model="form.device_type" :options="typeOptions" />
          </label>
          <div class="row q-col-gutter-sm">
            <div class="col-8">
              <label class="space-y-1 text-sm">
                <span>IP-Adresse oder Hostname</span>
                <Input v-model="form.ip" required />
              </label>
            </div>
            <div class="col-4">
              <label class="space-y-1 text-sm">
                <span>Port</span>
                <Input v-model.number="form.port" type="number" />
              </label>
            </div>
          </div>
          <label class="space-y-1 text-sm">
            <span>SNMP Community</span>
            <Input v-model="form.community" />
            <span class="block text-xs text-muted-foreground">
              Wird maskiert angezeigt; unverändert lassen behält den gespeicherten Wert.
            </span>
          </label>
          <label class="space-y-1 text-sm">
            <span>Beschreibung</span>
            <Input v-model="form.description" />
          </label>
          <label class="space-y-1 text-sm">
            <span>Offline nach (Minuten ohne Antwort)</span>
            <Input v-model.number="form.offline_minutes" type="number" />
          </label>
          <Switch v-model="form.enabled" label="Aktiv" />
          <Tooltip>
            <template #trigger>
            <Switch v-model="form.email_alerts" label="E-Mail bei Alarm" />
            </template>
          </Tooltip>
          <Tooltip>
            <template #trigger>
            <UiButton variant="outline" class="full-width" :loading="discovering" :disable="!form.site || !form.ip" @click="discover"><Compass class="h-4 w-4" />Messwerte vom Gerät erkennen</UiButton>
            </template>
          </Tooltip>
        </CardHeader>

        <q-separator />

        <q-expansion-item
          v-model="mapExpanded"
          icon="tune"
          label="Messwerte (metric_map)"
          :caption="mapCaption"
        >
          <CardContent>
            <div class="text-caption text-grey-7 q-mb-sm">
              Leer lassen heißt: Standardprofil des Gerätetyps. Die OIDs kommen am
              besten aus <code>--dump</code> bzw. discover_snmp_device — hier
              nachtragen statt raten. Mit „Max-OID“ wird der Wert als Prozent
              gerechnet, mit „Faktor“ multipliziert.
            </div>
            <div
              v-for="(row, i) in mapRows"
              :key="`m${i}`"
              class="row q-col-gutter-xs q-mb-xs items-center"
            >
              <div class="col-3">
                <label class="space-y-1 text-sm"><span>Name</span><Input v-model="row.metric" /></label>
              </div>
              <div class="col-3">
                <label class="space-y-1 text-sm"><span>OID</span><Input v-model="row.oid" /></label>
              </div>
              <div class="col-3">
                <label class="space-y-1 text-sm"><span>Max-OID</span><Input v-model="row.max_oid" /></label>
              </div>
              <div class="col-2">
                <label class="space-y-1 text-sm"><span>Faktor</span><Input v-model="row.scale" /></label>
              </div>
              <div class="col-1 text-right">
                <UiButton variant="ghost" size="icon" aria-label="close" @click="mapRows.splice(i, 1)"><X class="h-4 w-4" /></UiButton>
              </div>
            </div>
            <UiButton variant="ghost" @click="mapRows.push({ metric: '', oid: '', max_oid: '', scale: '' })"><Plus class="h-4 w-4" />Zeile</UiButton>
          </CardContent>
        </q-expansion-item>

        <q-separator />

        <q-expansion-item
          icon="notifications"
          label="Schwellwerte"
          :caption="thresholdCaption"
        >
          <CardFooter>
            <div class="text-caption text-grey-7 q-mb-sm">
              Leer lassen heißt: Standardwerte des Gerätetyps. Ein Name mit Punkt am
              Ende gilt als Präfix — <code>supply.</code> trifft damit jede Farbe.
            </div>
            <div
              v-for="(row, i) in thresholdRows"
              :key="`t${i}`"
              class="row q-col-gutter-xs q-mb-xs items-center"
            >
              <div class="col-4">
                <label class="space-y-1 text-sm"><span>Name / Präfix</span><Input v-model="row.metric" /></label>
              </div>
              <div class="col-2">
                <label class="space-y-1 text-sm"><span>Warnung</span><Input v-model="row.warning" /></label>
              </div>
              <div class="col-2">
                <label class="space-y-1 text-sm"><span>Alarm</span><Input v-model="row.error" /></label>
              </div>
              <div class="col-3">
                <label class="space-y-1 text-sm">
                  <span>Richtung</span>
                  <Select v-model="row.direction" :options="directionOptions" />
                </label>
              </div>
              <div class="col-1 text-right">
                <UiButton variant="ghost" size="icon" aria-label="close" @click="thresholdRows.splice(i, 1)"><X class="h-4 w-4" /></UiButton>
              </div>
            </div>
            <UiButton variant="ghost" @click="
                thresholdRows.push({
                  metric: '',
                  warning: '',
                  error: '',
                  direction: 'below',
                })
              "><Plus class="h-4 w-4" />Zeile</UiButton>
          </CardFooter>
        </q-expansion-item>

        <q-separator />

        <CardFooter class="justify-end">
          <UiButton variant="ghost" v-close-popup>Abbrechen</UiButton>
          <UiButton variant="ghost" type="submit" :loading="saving">Speichern</UiButton>
        </CardFooter>
      </q-form>
    </Card>
  </q-dialog>
</template>

<script setup>
import { ref, computed, onMounted } from "vue";
import { X, Compass, Plus } from "lucide-vue-next";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useDialogPluginComponent } from "quasar";
import { useSiteDropdown } from "@/composables/clients";
import { addSnmpDevice, editSnmpDevice, discoverSnmpDevice } from "@/api/qdtSnmp";
import { notifyError, notifySuccess } from "@/utils/notify";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";
import Input from "@/components/ui/Input.vue";
import Select from "@/components/ui/Select.vue";
import Switch from "@/components/ui/Switch.vue";

const props = defineProps({
  device: Object,
  // prefill comes from the subnet scan: site/ip/name of a device to register
  prefill: Object,
  autoDiscover: Boolean,
});

defineEmits([...useDialogPluginComponent.emits]);
const { dialogRef, onDialogHide, onDialogOK } = useDialogPluginComponent();

const { siteOptions, getSiteOptions } = useSiteDropdown();

const typeOptions = [
  { value: "printer", label: "Drucker" },
  { value: "ups", label: "USV" },
  { value: "switch", label: "Switch" },
  { value: "firewall", label: "Firewall" },
  { value: "nas", label: "NAS" },
  { value: "other", label: "Sonstiges" },
];

const directionOptions = [
  { value: "below", label: "unterschreitet" },
  { value: "above", label: "überschreitet" },
];

const saving = ref(false);
const discovering = ref(false);
const mapExpanded = ref(false);
const form = ref(
  props.device
    ? { ...props.device }
    : {
        site: props.prefill?.site ?? null,
        name: props.prefill?.name ?? "",
        device_type: "printer",
        ip: props.prefill?.ip ?? "",
        port: 161,
        community: "public",
        description: "",
        offline_minutes: 30,
        enabled: true,
        email_alerts: false,
      },
);

/** The json fields are edited as rows; raw json in a textarea is too easy to break. */
const mapRows = ref(
  Object.entries(props.device?.metric_map ?? {}).map(([metric, spec]) => ({
    metric,
    oid: spec.oid ?? "",
    max_oid: spec.max_oid ?? "",
    scale: spec.scale ?? "",
  })),
);

const thresholdRows = ref(
  Object.entries(props.device?.thresholds ?? {}).map(([metric, spec]) => ({
    metric,
    warning: spec.warning ?? "",
    error: spec.error ?? "",
    direction: spec.direction ?? "below",
  })),
);

const mapCaption = computed(() =>
  mapRows.value.length ? `${mapRows.value.length} Einträge` : "Standardprofil",
);
const thresholdCaption = computed(() =>
  thresholdRows.value.length
    ? `${thresholdRows.value.length} Einträge`
    : "Standardwerte",
);

/** Number("abc") is NaN, which the browser would happily send as a json NaN */
function numberOrNull(value) {
  const trimmed = String(value ?? "").trim().replace(",", ".");
  if (!trimmed) return null;
  const parsed = Number(trimmed);
  return Number.isFinite(parsed) ? parsed : null;
}

function buildMetricMap() {
  const out = {};
  for (const row of mapRows.value) {
    if (!row.metric?.trim() || !row.oid?.trim()) continue;
    const spec = { oid: row.oid.trim() };
    if (String(row.max_oid).trim()) spec.max_oid = String(row.max_oid).trim();
    const scale = numberOrNull(row.scale);
    if (scale !== null) spec.scale = scale;
    out[row.metric.trim()] = spec;
  }
  return out;
}

function buildThresholds() {
  const out = {};
  for (const row of thresholdRows.value) {
    if (!row.metric?.trim()) continue;
    const spec = {};
    // an empty box means "no level of this kind", not zero
    const warning = numberOrNull(row.warning);
    const error = numberOrNull(row.error);
    if (warning !== null) spec.warning = warning;
    if (error !== null) spec.error = error;
    if (!("warning" in spec) && !("error" in spec)) continue;
    spec.direction = row.direction || "below";
    out[row.metric.trim()] = spec;
  }
  return out;
}

async function discover() {
  discovering.value = true;
  try {
    const result = await discoverSnmpDevice({
      site: form.value.site,
      ip: form.value.ip,
      port: form.value.port,
      // a masked community means "the stored one", the server resolves it
      community: form.value.community,
      device: props.device?.id,
    });
    const suggestion = Object.entries(result?.suggested_metric_map ?? {});
    if (!suggestion.length) {
      notifyError("Das Gerät hat keine verwertbaren Messwerte gemeldet");
      return;
    }
    mapRows.value = suggestion.map(([metric, spec]) => ({
      metric,
      oid: spec.oid ?? "",
      max_oid: spec.max_oid ?? "",
      scale: spec.scale ?? "",
    }));
    mapExpanded.value = true;
    notifySuccess(
      result.sys_descr
        ? `${suggestion.length} Messwerte erkannt (${result.sys_descr})`
        : `${suggestion.length} Messwerte erkannt`,
    );
  } catch (e) {
    notifyError(e.response?.data ?? "Erkennen fehlgeschlagen");
  } finally {
    discovering.value = false;
  }
}

async function submit() {
  saving.value = true;
  const payload = {
    ...form.value,
    metric_map: buildMetricMap(),
    thresholds: buildThresholds(),
  };
  try {
    if (props.device) {
      await editSnmpDevice(props.device.id, payload);
      notifySuccess("Gerät gespeichert");
    } else {
      await addSnmpDevice(payload);
      notifySuccess("Gerät angelegt");
    }
    onDialogOK();
  } catch (e) {
    notifyError(e.response?.data ?? "Speichern fehlgeschlagen");
  }
  saving.value = false;
}

onMounted(() => {
  getSiteOptions();
  // the scan dialog hands over a fresh find: walk it right away so the
  // metric_map suggestion is there when the user reviews the form
  if (props.autoDiscover && form.value.site && form.value.ip) discover();
});
</script>
