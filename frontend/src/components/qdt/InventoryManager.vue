<template>
  <q-dialog ref="dialogRef" maximized @hide="onDialogHide">
    <Card class="inventory-workspace">
      <div class="flex items-center gap-2 px-4 py-2 min-h-10 text-sm bg-transparent text-foreground">
        <Packages class="h-4 w-4" />
        <span class="text-base font-semibold tracking-tight">
          Inventarverwaltung
        </span>
        <div class="flex-1 min-w-0" />
        <UiButton variant="ghost" size="icon" aria-label="Schließen" @click="onDialogCancel"><X class="h-4 w-4" /></UiButton>
      </div>
      <div class="inventory-shell p-6 space-y-6">
                       
        <div class="flex flex-wrap items-start justify-between gap-3">
          <div>
            <h1 class="text-xl font-semibold tracking-tight">
              Geräte und Geräteprofile
            </h1>
            <p class="text-sm text-muted-foreground">
              Stammdaten, Zuordnung und Lebenszyklus an einem Ort.
            </p>
          </div>
          <UiButton
            v-if="options.can_manage"
            variant="brand"
            size="sm"
            :disabled="!options.sites.length"
            @click="tab === 'assets' ? openAsset() : openProfile()"
          >
            <Plus class="h-4 w-4" />
            {{ tab === "assets" ? "Gerät erfassen" : "Profil erstellen" }}
          </UiButton>
        </div>

                             
        <div
          v-if="error"
          class="flex items-start gap-2 rounded-md border border-destructive/50 bg-destructive/10 p-3 text-sm text-destructive"
        >
          <AlertCircle class="mt-0.5 h-4 w-4 shrink-0" />
          <p class="flex-1">{{ error }}</p>
          <UiButton variant="outline" size="sm" @click="initialize">
            Erneut laden
          </UiButton>
        </div>

                     
        <div
          class="inline-flex h-9 items-center gap-1 rounded-lg bg-muted p-1 text-muted-foreground"
          role="tablist"
        >
          <button
            v-for="t in tabs"
            :key="t.value"
            type="button"
            role="tab"
            :aria-selected="tab === t.value"
            :class="[ 'inline-flex items-center gap-1.5 whitespace-nowrap rounded-md px-3 py-1 text-sm font-medium transition-all', tab === t.value ? 'bg-background text-foreground shadow-sm' : 'hover:text-foreground', ]"
            @click="tab = t.value"
          >
            <component :is="t.icon" class="h-3.5 w-3.5" />
            {{ t.label }}
          </button>
        </div>

        <Separator />

        <div v-if="tab === 'assets'" class="space-y-4">
                          
          <div class="grid gap-2 sm:grid-cols-12">
            <div class="relative sm:col-span-4">
              <Search
                class="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground"
              />
              <input
                v-model="filters.search"
                type="text"
                placeholder="Name, Inventarnummer, Seriennummer, IP…"
                class="h-9 w-full rounded-md border border-input bg-background pl-8 pr-3 text-sm shadow-xs focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background"
                @input="reload"
              />
            </div>
            <div class="sm:col-span-2">
              <tactical-dropdown
                v-model="filters.site"
                label="Standort"
                :options="siteOptions"
                outlined
                clearable
                map-options
                @update:model-value="reload"
              />
            </div>
            <div class="sm:col-span-2">
              <tactical-dropdown
                v-model="filters.category"
                label="Kategorie"
                :options="categoryOptions"
                outlined
                clearable
                map-options
                @update:model-value="reload"
              />
            </div>
            <div class="sm:col-span-2">
              <tactical-dropdown
                v-model="filters.state"
                label="Lebenszyklus"
                :options="stateOptions"
                outlined
                clearable
                map-options
                @update:model-value="reload"
              />
            </div>
            <div class="sm:col-span-2">
              <tactical-dropdown
                v-model="filters.source"
                label="Quelle"
                :options="sourceFilterOptions"
                outlined clearable map-options
                @update:model-value="reload"
              />
            </div>
          </div>
          <q-table
            :rows="assets"
            :columns="columns"
            row-key="id"
            flat
            bordered
            :loading="loading"
            v-model:pagination="pagination"
            :rows-per-page-options="[50]"
            no-data-label="Keine Geräteakten für diese Auswahl."
            @request="requestPage"
            @row-click="(_, row) => openAsset(row)"
          >
            <template #top
              ><span>{{ pagination.rowsNumber }} Geräteakten</span
              ><div class="flex-1 min-w-0" /><UiButton
                variant="outline"
                size="sm"
                :disabled="exporting"
                @click="exportCsv"
              >
                <Loader2 v-if="exporting" class="h-4 w-4 animate-spin" />
                <Download v-else class="h-4 w-4" />
                CSV der Auswahl
              </UiButton></template>
            <template #body-cell-name="props"
              ><q-td :props="props"
                ><q-btn
                  flat
                  no-caps
                  class="inventory-name"
                  :label="props.row.name"
                  @click.stop="openAsset(props.row)"
                />
                <div class="text-caption text-grey-7">
                  {{
                    props.row.model_name ||
                    props.row.detected?.model ||
                    props.row.serial_number ||
                    "Geräteakte"
                  }}
                </div></q-td
              ></template
            >
            <template #body-cell-state="props"
              ><q-td :props="props"
                ><q-badge
                  outline
                  :color="
                    props.row.state === 'active'
                      ? 'positive'
                      : props.row.state === 'repair'
                        ? 'warning'
                        : 'grey-7'
                  "
                  >{{ states[props.row.state] || props.row.state }}</q-badge
                ></q-td
              ></template
            >
            <template #body-cell-source="props"><q-td :props="props">
              <q-badge outline :color="sourceColor(props.row.detected)" :label="sourceLabel(props.row.detected)" />
              <div class="text-caption text-grey-7 q-mt-xs">{{ sourceSeen(props.row.detected) }}</div>
            </q-td></template>
            <template #body-cell-warranty_until="props"
              ><q-td :props="props"
                ><span
                  :class="overdue(props.row.warranty_until) ? 'text-negative' : ''"
                  >{{ props.value || "–" }}</span
                ></q-td
              ></template
            >
            <template #body-cell-maintenance_due="props"
              ><q-td :props="props"
                ><span
                  :class="due(props.row.maintenance_due) ? 'text-negative text-weight-bold' : ''"
                  >{{ props.value || "–" }}</span
                ></q-td
              ></template
            >
          </q-table>
          <div v-if="options.can_manage" class="mt-4">
            <UiButton
              variant="outline"
              size="sm"
              :disabled="!filters.site || importing"
              @click="importSources"
            >
              <Loader2 v-if="importing" class="h-4 w-4 animate-spin" />
              <ListPlus v-else class="h-4 w-4" />
              Vorhandene Rechner und SNMP-Geräte übernehmen
            </UiButton>
            <p class="text-caption mt-2">
              Wähle einen Standort. Übernommen werden dessen vorhandene
              technische Geräte, unabhängig von den übrigen Listenfiltern;
              bestehende Zuordnungen bleiben erhalten.
            </p>
          </div>
        </div>
        <div v-else>
          <p>
            Profile gelten innerhalb eines Kunden. Profil-Zusatzfelder werden
            live übernommen; eigene Gerätewerte haben Vorrang.
          </p>
          <q-table
            :rows="profiles"
            :columns="profileColumns"
            row-key="id"
            flat
            bordered
            :loading="loading"
            no-data-label="Noch keine Modellprofile."
            @row-click="(_, row) => openProfile(row)"
          />
        </div>
      </div>
    </Card>
  </q-dialog>

  <q-dialog v-model="assetOpen" persistent>
    <Card class="inventory-device-dialog">
      <div class="flex items-center gap-2 px-4 py-2 min-h-10 text-sm"><span>{{
          form.id
            ? form.inventory_number + " · " + form.name
            : "Neue Geräteakte"
        }}</span
        ><div class="flex-1 min-w-0" /><UiButton variant="ghost" size="icon" aria-label="Geräteakte schließen" :disable="saving" @click="assetOpen = false"><X class="h-4 w-4" /></UiButton></div>
      <q-form @submit.prevent="saveAsset">
        <CardContent>
          <q-banner v-if="formError" class="bg-red-1 text-negative mb-4">{{
            formError
          }}</q-banner>
          <q-tabs v-model="assetTab" align="left" dense no-caps inline-label
            ><q-tab
              v-if="form.id"
              name="overview"
              label="Geräteübersicht"
              icon="devices" /><q-tab name="master" label="Stammdaten" /><q-tab
              name="lifecycle"
              label="Kauf & Wartung" /><q-tab
              name="details"
              label="Zusatzangaben" /><q-tab
              v-if="form.id"
              name="history"
              label="Änderungsverlauf"
          /></q-tabs>
          <q-tab-panels v-model="assetTab" keep-alive>
            <q-tab-panel v-if="form.id" name="overview" class="px-0"
              ><DeviceOverview
                :key="form.id"
                :can-manage="options.can_manage"
                :asset="form"
                :category-label="categories[form.category] || form.category"
                :state-label="states[form.state] || form.state"
            /></q-tab-panel>
            <q-tab-panel name="master" class="px-0">
              <div class="row gap-4">
                <q-select
                  v-model="form.site"
                  class="col-12 col-sm-6"
                  outlined
                  dense
                  emit-value
                  map-options
                  :options="siteOptions"
                  label="Standort *"
                  :readonly="!options.can_manage"
                  @update:model-value="siteChanged"
                />
                <q-select
                  v-model="source"
                  class="col-12 col-sm-6"
                  outlined
                  dense
                  emit-value
                  map-options
                  clearable
                  :options="sourceOptions"
                  label="Technische Quelle (optional)"
                  :loading="sourcesLoading"
                  :readonly="!options.can_manage"
                  @update:model-value="sourceSelected"
                />
                <q-input
                  v-model="form.inventory_number"
                  class="col-12 col-sm-6"
                  outlined
                  dense
                  label="Inventarnummer *"
                  maxlength="100"
                  :readonly="!options.can_manage"
                />
                <q-input
                  v-model="form.name"
                  class="col-12 col-sm-6"
                  outlined
                  dense
                  label="Gerätename *"
                  maxlength="255"
                  :readonly="!options.can_manage"
                />
                <q-select
                  v-model="form.profile"
                  class="col-12 col-sm-6"
                  outlined
                  dense
                  emit-value
                  map-options
                  clearable
                  :options="assetProfileOptions"
                  label="Modellprofil"
                  :readonly="!options.can_manage"
                  @update:model-value="profileSelected"
                />
                <q-select
                  v-model="form.category"
                  class="col-12 col-sm-6"
                  outlined
                  dense
                  emit-value
                  map-options
                  :options="categoryOptions"
                  label="Kategorie"
                  :readonly="!options.can_manage"
                />
                <q-select
                  v-model="form.state"
                  class="col-12 col-sm-6"
                  outlined
                  dense
                  emit-value
                  map-options
                  :options="stateOptions"
                  label="Lebenszyklusstatus"
                  :readonly="!options.can_manage"
                />
                <q-input
                  v-for="field in masterFields"
                  :key="field.key"
                  v-model="form[field.key]"
                  class="col-12 col-sm-6"
                  outlined
                  dense
                  :label="field.label"
                  :maxlength="field.max || 255"
                  :readonly="!options.can_manage"
                />
              </div>
            </q-tab-panel>
            <q-tab-panel name="lifecycle" class="px-0">
              <div class="row gap-4">
                <q-input
                  v-model="form.supplier"
                  class="col-12 col-sm-6"
                  outlined
                  dense
                  label="Lieferant"
                  maxlength="255"
                  :readonly="!options.can_manage"
                />
                <q-input
                  v-model="form.purchase_price"
                  class="col-12 col-sm-6"
                  outlined
                  dense
                  label="Kaufpreis (EUR)"
                  type="number"
                  min="0"
                  step="0.01"
                  :readonly="!options.can_manage"
                />
                <q-input
                  v-for="field in dateFields"
                  :key="field.key"
                  v-model="form[field.key]"
                  class="col-12 col-sm-6"
                  outlined
                  dense
                  type="date"
                  stack-label
                  :label="field.label"
                  :readonly="!options.can_manage"
                />
              </div>
              <p class="text-caption mt-4">
                Wartungstermine werden dokumentiert; es werden keine
                automatischen Nachrichten versendet. Geräte werden über den
                Status stillgelegt oder ausgesondert, ihre Akte bleibt erhalten.
              </p>
            </q-tab-panel>
            <q-tab-panel name="details" class="px-0">
              <q-input
                v-model="form.documentation_url"
                outlined
                dense
                label="Dokumentation / Dokumentenlink (https://…)"
                maxlength="1000"
                :readonly="!options.can_manage"
                class="mb-4"
              />
              <q-input
                v-model="form.notes"
                outlined
                type="textarea"
                label="Notizen"
                maxlength="20000"
                :readonly="!options.can_manage"
                class="mb-4"
              />
              <div class="text-subtitle2 mb-2">Eigene Zusatzfelder</div>
              <InventoryFields
                v-model:entries="assetFields"
                :readonly="!options.can_manage"
              />
              <div v-if="Object.keys(profileDefaults).length" class="mt-4">
                <div class="text-subtitle2">Vorgaben aus dem Profil</div>
                <div v-for="(value, key) in profileDefaults" :key="key">
                  {{ key }}: {{ value
                  }}<span v-if="assetFields.some((f) => f.key === key)">
                    · am Gerät überschrieben</span
                  >
                </div>
              </div>
            </q-tab-panel>
            <q-tab-panel name="history" class="px-0">
              <p v-if="!events.length">Noch kein Änderungsverlauf vorhanden.</p>
              <div v-for="event in events" :key="event.id" class="mb-6">
                <strong
                  >{{ new Date(event.timestamp).toLocaleString() }} ·
                  {{ event.actor_name }}</strong
                >
                <div
                  v-for="(change, field) in event.changes"
                  :key="field"
                  class="inventory-change"
                >
                  {{ fieldLabels[field] || field }}:
                  {{ displayChange(change.before) }} →
                  {{ displayChange(change.after) }}
                </div>
              </div>
              <UiButton variant="ghost" v-if="historyNext" @click="loadHistory(true)">Ältere Änderungen laden</UiButton>
            </q-tab-panel>
          </q-tab-panels>
        </CardContent>
        <CardFooter class="justify-end"><UiButton variant="ghost" :disable="saving" @click="assetOpen = false">Schließen</UiButton><UiButton variant="default" v-if="options.can_manage" type="submit" :loading="saving">Speichern</UiButton></CardFooter>
      </q-form>
    </Card>
  </q-dialog>

  <q-dialog v-model="profileOpen" persistent>
    <Card style="width: 760px; max-width: 96vw">
      <div class="flex items-center gap-2 px-4 py-2 min-h-10 text-sm"><span>{{
          profileForm.id ? "Modellprofil bearbeiten" : "Modellprofil erstellen"
        }}</span
        ><div class="flex-1 min-w-0" /><UiButton variant="ghost" size="icon" aria-label="Profil schließen" :disable="saving" @click="profileOpen = false"><X class="h-4 w-4" /></UiButton></div>
      <q-form @submit.prevent="saveProfile">
        <CardContent class="gap-4">
          <q-banner v-if="formError" class="bg-red-1 text-negative">{{
            formError
          }}</q-banner>
          <q-select
            v-model="profileForm.client"
            outlined
            dense
            emit-value
            map-options
            :options="clientOptions"
            label="Kunde *"
            :readonly="!!profileForm.id || !options.can_manage"
          />
          <q-input
            v-model="profileForm.name"
            outlined
            dense
            label="Profilname *"
            maxlength="120"
            :readonly="!options.can_manage"
          />
          <q-select
            v-model="profileForm.category"
            outlined
            dense
            emit-value
            map-options
            :options="categoryOptions"
            label="Kategorie"
            :readonly="!options.can_manage"
          />
          <q-input
            v-model="profileForm.manufacturer"
            outlined
            dense
            label="Hersteller"
            maxlength="120"
            :readonly="!options.can_manage"
          />
          <q-input
            v-model="profileForm.model_name"
            outlined
            dense
            label="Modell"
            maxlength="120"
            :readonly="!options.can_manage"
          />
          <q-input
            v-model="profileForm.documentation_url"
            outlined
            dense
            label="Dokumentationslink"
            maxlength="1000"
            :readonly="!options.can_manage"
          />
          <q-input
            v-model="profileForm.notes"
            outlined
            type="textarea"
            label="Profilnotizen"
            maxlength="20000"
            :readonly="!options.can_manage"
          />
          <div class="text-subtitle2">Gemeinsame Zusatzfelder</div>
          <InventoryFields
            v-model:entries="profileFields"
            :readonly="!options.can_manage"
          />
          <p class="text-caption">
            Änderungen an diesen Vorgaben wirken auf alle zugewiesenen Geräte
            ohne eigene Überschreibung. Hersteller und Modell werden bei der
            Profilwahl nur in leere Stammdatenfelder übernommen.
          </p>
        </CardContent>
        <CardFooter class="justify-end"><UiButton variant="ghost" :disable="saving" @click="profileOpen = false">Schließen</UiButton><UiButton variant="default" v-if="options.can_manage" type="submit" :loading="saving">Speichern</UiButton></CardFooter>
      </q-form>
    </Card>
  </q-dialog>
</template>

<script setup>
import { notifyCreate } from "@/utils/notify";
import { computed, onMounted, ref } from "vue";
import axios from "axios";
import { useDialogPluginComponent } from "quasar";
import {
  Packages,
  Plus,
  AlertCircle,
  Search,
  Download,
  Loader2,
  ListPlus,
  LayoutGrid,
  Bookmark,
} from "lucide-vue-next";
import UiButton from "@/components/ui/Button.vue";
import Separator from "@/components/ui/Separator.vue";
import InventoryFields from "./InventoryFields.vue";
import DeviceOverview from "./DeviceOverview.vue";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";

const tabs = [
  { value: "assets", label: "Geräteakten", icon: LayoutGrid },
  { value: "profiles", label: "Modellprofile", icon: Bookmark },
];
defineEmits([...useDialogPluginComponent.emits]);
const props = defineProps({ agentId: { type: String, default: "" } });
const { dialogRef, onDialogHide, onDialogCancel } = useDialogPluginComponent();
const base = "/qdt_inventory";
const importing = ref(false);
const tab = ref("assets"),
  assetTab = ref("master");
const options = ref({
  sites: [],
  categories: [],
  states: [],
  can_manage: false,
});
const assets = ref([]),
  profiles = ref([]),
  loading = ref(false),
  saving = ref(false),
  exporting = ref(false);
const error = ref(""),
  formError = ref(""),
  assetOpen = ref(false),
  profileOpen = ref(false);
const filters = ref({ search: "", site: null, category: null, state: null, source: null });
const pagination = ref({ page: 1, rowsPerPage: 50, rowsNumber: 0 });
const form = ref({}),
  profileForm = ref({}),
  assetFields = ref([]),
  profileFields = ref([]);
const sources = ref({ agents: [], snmp_devices: [] }),
  sourcesLoading = ref(false);
const events = ref([]),
  historyNext = ref(false),
  historyPage = ref(1);
const categories = {
  computer: "Rechner",
  server: "Server",
  printer: "Drucker",
  network: "Netzwerk",
  ups: "USV",
  nas: "NAS",
  display: "Monitor",
  phone: "Telefon",
  other: "Sonstiges",
};
const states = {
  planned: "Geplant",
  stock: "Lager",
  active: "Im Einsatz",
  repair: "In Reparatur",
  retired: "Stillgelegt",
  disposed: "Ausgesondert",
};
const categoryOptions = computed(() =>
  options.value.categories.map((value) => ({
    value,
    label: categories[value] || value,
  })),
);
const stateOptions = computed(() =>
  options.value.states.map((value) => ({
    value,
    label: states[value] || value,
  })),
);
const sourceFilterOptions = [
  { value: "agent", label: "RMM-Agent" },
  { value: "snmp", label: "SNMP-Gerät" },
  { value: "manual", label: "Manuell" },
];
const siteOptions = computed(() =>
  options.value.sites.map((s) => ({
    value: s.id,
    label: `${s.client_name} / ${s.name}`,
  })),
);
const clientOptions = computed(() => [
  ...new Map(
    options.value.sites.map((s) => [
      s.client_id,
      { value: s.client_id, label: s.client_name },
    ]),
  ).values(),
]);
const siteClient = computed(
  () => options.value.sites.find((s) => s.id === form.value.site)?.client_id,
);
const assetProfileOptions = computed(() =>
  profiles.value
    .filter((p) => p.client === siteClient.value)
    .map((p) => ({ value: p.id, label: p.name })),
);
const profileDefaults = computed(
  () => profiles.value.find((p) => p.id === form.value.profile)?.defaults || {},
);
const source = computed({
  get: () =>
    form.value.agent
      ? `agent:${form.value.agent}`
      : form.value.snmp_device
        ? `snmp:${form.value.snmp_device}`
        : null,
  set: (value) => {
    const [kind, id] = (value || "").split(":");
    form.value.agent = kind === "agent" ? Number(id) : null;
    form.value.snmp_device = kind === "snmp" ? Number(id) : null;
  },
});
const sourceOptions = computed(() => [
  ...sources.value.agents.map((a) => ({
    value: `agent:${a.id}`,
    label: `Rechner: ${a.hostname}${a.asset__id && a.asset__id !== form.value.id ? " (bereits erfasst)" : ""}`,
    disable: !!a.asset__id && a.asset__id !== form.value.id,
  })),
  ...sources.value.snmp_devices.map((d) => ({
    value: `snmp:${d.id}`,
    label: `SNMP: ${d.name}${d.asset__id && d.asset__id !== form.value.id ? " (bereits erfasst)" : ""}`,
    disable: !!d.asset__id && d.asset__id !== form.value.id,
  })),
]);
const masterFields = [
  { key: "manufacturer", label: "Hersteller", max: 120 },
  { key: "model_name", label: "Modell", max: 120 },
  { key: "serial_number", label: "Seriennummer" },
  { key: "location", label: "Gebäude / Raum / Rack" },
  { key: "assigned_to", label: "Verantwortlich / zugewiesen an" },
];
const dateFields = [
  { key: "purchase_date", label: "Kaufdatum" },
  { key: "warranty_until", label: "Garantie bis" },
  { key: "maintenance_due", label: "Nächste Wartung" },
];
const fieldLabels = {
  inventory_number: "Inventarnummer",
  name: "Name",
  site: "Standort",
  profile: "Profil",
  agent: "Rechnerquelle",
  snmp_device: "SNMP-Quelle",
  state: "Status",
  category: "Kategorie",
  notes: "Notizen",
  attributes: "Zusatzfelder",
  supplier: "Lieferant",
  purchase_price: "Kaufpreis",
  documentation_url: "Dokumentation",
  ...Object.fromEntries(
    [...masterFields, ...dateFields].map((f) => [f.key, f.label]),
  ),
};
const columns = [
  {
    name: "inventory_number",
    label: "Inventarnummer",
    field: "inventory_number",
    align: "left",
  },
  { name: "name", label: "Gerät", field: "name", align: "left" },
  {
    name: "site",
    label: "Kunde / Standort",
    field: (r) => `${r.client_name} / ${r.site_name}`,
    align: "left",
  },
  {
    name: "category",
    label: "Kategorie",
    field: (r) => categories[r.category],
    align: "left",
  },
  {
    name: "state",
    label: "Status",
    field: (r) => states[r.state],
    align: "left",
  },
  {
    name: "assigned_to",
    label: "Zuständig",
    field: "assigned_to",
    align: "left",
  },
  { name: "source", label: "Technische Quelle", field: (r) => r.detected?.source || "manual", align: "left" },
  {
    name: "warranty_until",
    label: "Garantie bis",
    field: "warranty_until",
    align: "left",
  },
  {
    name: "maintenance_due",
    label: "Wartung fällig",
    field: "maintenance_due",
    align: "left",
  },
];
const profileColumns = [
  { name: "name", label: "Profil", field: "name", align: "left" },
  {
    name: "client",
    label: "Kunde",
    field: (r) => clientOptions.value.find((c) => c.value === r.client)?.label,
    align: "left",
  },
  {
    name: "category",
    label: "Kategorie",
    field: (r) => categories[r.category],
    align: "left",
  },
  {
    name: "manufacturer",
    label: "Hersteller",
    field: "manufacturer",
    align: "left",
  },
  { name: "model_name", label: "Modell", field: "model_name", align: "left" },
];
const today = () => {
  const d = new Date();
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
};
const overdue = (value) => value && value < today();
const due = (value) => value && value <= today();
const sourceLabel = (detected) => {
  if (!detected?.source) return "Manuell";
  const source = detected.source === "agent" ? "RMM-Agent" : "SNMP";
  return `${source} · ${detected.status || "unbekannt"}`;
};
const sourceColor = (detected) => detected?.status === "online" ? "positive" : detected?.status === "offline" ? "negative" : detected?.source ? "warning" : "grey-7";
const sourceSeen = (detected) => detected?.last_seen
  ? `Zuletzt ${new Intl.DateTimeFormat("de-DE", { dateStyle: "short", timeStyle: "short" }).format(new Date(detected.last_seen))}`
  : detected?.source ? "Noch nie gesehen" : "Keine Live-Daten";
const displayChange = (value) =>
  value === null || value === undefined || value === ""
    ? "–"
    : typeof value === "object"
      ? JSON.stringify(value)
      : value;
const message = (e) =>
  e.response?.data
    ? typeof e.response.data === "string"
      ? e.response.data
      : JSON.stringify(e.response.data)
    : e.message;
const entries = (value) =>
  Object.entries(value || {}).map(([key, value]) => ({ key, value }));
function attributes(list) {
  const out = {};
  for (const entry of list) {
    const key = entry.key.trim();
    if (!key || Object.hasOwn(out, key))
      throw new Error("Zusatzfelder benötigen eindeutige, nicht leere Namen.");
    Object.defineProperty(out, key, {
      value: entry.value,
      enumerable: true,
      configurable: true,
    });
  }
  return out;
}
function params() {
  return Object.fromEntries(
    Object.entries(filters.value).filter(([, v]) => v !== null && v !== ""),
  );
}
let requestVersion = 0,
  sourceVersion = 0;
async function loadAssets(page = 1) {
  const version = ++requestVersion;
  loading.value = true;
  try {
    const { data } = await axios.get(`${base}/assets/`, {
      params: { ...params(), page },
    });
    if (version !== requestVersion) return;
    assets.value = data.results;
    pagination.value = { page, rowsPerPage: 50, rowsNumber: data.count };
    error.value = "";
  } catch (e) {
    if (version === requestVersion) error.value = message(e);
  } finally {
    if (version === requestVersion) loading.value = false;
  }
}
const reload = () => loadAssets(1);
const requestPage = ({ pagination: p }) => loadAssets(p.page);
async function initialize() {
  try {
    const [o, p] = await Promise.all([
      axios.get(`${base}/options/`),
      axios.get(`${base}/profiles/`),
    ]);
    options.value = o.data;
    profiles.value = p.data;
    await reload();
    if (props.agentId) {
      const url = `${base}/from-agent/${encodeURIComponent(props.agentId)}/`;
      let record;
      try {
        record = (await axios.get(url)).data;
      } catch (e) {
        if (e.response?.status !== 404) throw e;
        if (!options.value.can_manage)
          throw new Error(
            "Für diesen Rechner gibt es noch keine Geräteakte. Zum Anlegen wird die Berechtigung zur Standortverwaltung benötigt.",
          );
        record = (await axios.post(url, {})).data;
        await reload();
      }
      await openAsset(record);
    }
  } catch (e) {
    error.value = message(e);
  }
}
async function loadSources() {
  const version = ++sourceVersion;
  sources.value = { agents: [], snmp_devices: [] };
  if (!form.value.site) {
    sourcesLoading.value = false;
    return;
  }
  sourcesLoading.value = true;
  try {
    const { data } = await axios.get(`${base}/sources/`, {
      params: { site: form.value.site },
    });
    if (version === sourceVersion) sources.value = data;
  } catch (e) {
    if (version === sourceVersion) formError.value = message(e);
  } finally {
    if (version === sourceVersion) sourcesLoading.value = false;
  }
}
function siteChanged() {
  form.value.agent = null;
  form.value.snmp_device = null;
  form.value.profile = null;
  form.value.detected = {};
  loadSources();
}
function sourceSelected() {
  form.value.detected = {};
  const a = sources.value.agents.find((a) => a.id === form.value.agent);
  const d = sources.value.snmp_devices.find(
    (d) => d.id === form.value.snmp_device,
  );
  if (!form.value.name) form.value.name = a?.hostname || d?.name || "";
  if (!form.value.inventory_number)
    form.value.inventory_number = a ? `PC-${a.id}` : d ? `SNMP-${d.id}` : "";
  if (!form.value.profile)
    form.value.category = a
      ? a.monitoring_type === "server"
        ? "server"
        : "computer"
      : d
        ? {
            printer: "printer",
            ups: "ups",
            nas: "nas",
            server: "server",
            switch: "network",
            firewall: "network",
          }[d.device_type] || "other"
        : form.value.category;
}
function profileSelected() {
  const p = profiles.value.find((p) => p.id === form.value.profile);
  if (p) {
    form.value.category = p.category;
    for (const key of ["manufacturer", "model_name", "documentation_url"])
      if (!form.value[key]) form.value[key] = p[key];
  }
}
async function openAsset(row) {
  formError.value = "";
  assetTab.value = row ? "overview" : "master";
  events.value = [];
  historyNext.value = false;
  try {
    form.value = row
      ? (await axios.get(`${base}/assets/${row.id}/`)).data
      : {
          site: filters.value.site,
          profile: null,
          agent: null,
          snmp_device: null,
          inventory_number: "",
          name: "",
          category: "other",
          state: "active",
          manufacturer: "",
          model_name: "",
          serial_number: "",
          location: "",
          assigned_to: "",
          supplier: "",
          purchase_date: null,
          purchase_price: null,
          warranty_until: null,
          maintenance_due: null,
          documentation_url: "",
          notes: "",
          attributes: {},
          detected: {},
        };
    assetFields.value = entries(form.value.attributes);
    assetOpen.value = true;
    await loadSources();
    if (row) await loadHistory();
  } catch (e) {
    error.value = message(e);
  }
}
async function loadHistory(more = false) {
  try {
    const page = more ? historyPage.value + 1 : 1;
    const { data } = await axios.get(
      `${base}/assets/${form.value.id}/history/`,
      { params: { page } },
    );
    events.value = more ? [...events.value, ...data.results] : data.results;
    historyNext.value = !!data.next;
    historyPage.value = page;
  } catch (e) {
    formError.value = message(e);
  }
}
async function saveAsset() {
  saving.value = true;
  formError.value = "";
  try {
    const keys = [
      "site",
      "profile",
      "agent",
      "snmp_device",
      "inventory_number",
      "name",
      "category",
      "state",
      "manufacturer",
      "model_name",
      "serial_number",
      "location",
      "assigned_to",
      "supplier",
      "purchase_date",
      "purchase_price",
      "warranty_until",
      "maintenance_due",
      "documentation_url",
      "notes",
    ];
    const payload = Object.fromEntries(keys.map((k) => [k, form.value[k]]));
    for (const key of [
      "purchase_date",
      "purchase_price",
      "warranty_until",
      "maintenance_due",
    ])
      if (payload[key] === "") payload[key] = null;
    payload.attributes = attributes(assetFields.value);
    if (form.value.id) {
      payload.expected_version = form.value.version;
      await axios.patch(`${base}/assets/${form.value.id}/`, payload);
    } else await axios.post(`${base}/assets/`, payload);
    assetOpen.value = false;
    notifyCreate({ type: "positive", message: "Geräteakte gespeichert" });
    await reload();
  } catch (e) {
    formError.value = message(e);
  } finally {
    saving.value = false;
  }
}
function openProfile(row) {
  formError.value = "";
  profileForm.value = row
    ? JSON.parse(JSON.stringify(row))
    : {
        client:
          clientOptions.value.length === 1
            ? clientOptions.value[0].value
            : null,
        name: "",
        category: "other",
        manufacturer: "",
        model_name: "",
        documentation_url: "",
        notes: "",
        defaults: {},
      };
  profileFields.value = entries(profileForm.value.defaults);
  profileOpen.value = true;
}
async function saveProfile() {
  saving.value = true;
  formError.value = "";
  try {
    const payload = Object.fromEntries(
      [
        "client",
        "name",
        "category",
        "manufacturer",
        "model_name",
        "documentation_url",
        "notes",
      ].map((k) => [k, profileForm.value[k]]),
    );
    payload.defaults = attributes(profileFields.value);
    if (profileForm.value.id) {
      payload.expected_version = profileForm.value.version;
      await axios.patch(`${base}/profiles/${profileForm.value.id}/`, payload);
    } else await axios.post(`${base}/profiles/`, payload);
    profiles.value = (await axios.get(`${base}/profiles/`)).data;
    profileOpen.value = false;
    notifyCreate({ type: "positive", message: "Profil gespeichert" });
    await reload();
  } catch (e) {
    formError.value = message(e);
  } finally {
    saving.value = false;
  }
}
async function importSources() {
  importing.value = true;
  try {
    const { data } = await axios.post(`${base}/import/`, {
      site: filters.value.site,
    });
    notifyCreate({
      type: data.conflicts.length ? "warning" : "positive",
      message: `${data.created} angelegt, ${data.already_linked} bereits zugeordnet, ${data.conflicts.length} Konflikte.`,
    });
    if (data.conflicts.length)
      error.value = `Diese Inventarnummern konnten nicht übernommen werden: ${data.conflicts.join(", ")}`;
    await loadAssets(1);
    if (data.conflicts.length)
      error.value = `Diese Inventarnummern konnten nicht übernommen werden: ${data.conflicts.join(", ")}`;
  } catch (e) {
    error.value = message(e);
  } finally {
    importing.value = false;
  }
}
async function exportCsv() {
  exporting.value = true;
  try {
    const { data } = await axios.get(`${base}/export/`, {
      params: params(),
      responseType: "blob",
    });
    const url = URL.createObjectURL(data);
    const link = document.createElement("a");
    link.href = url;
    link.download = "inventar.csv";
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  } catch (e) {
    error.value = message(e);
  } finally {
    exporting.value = false;
  }
}
onMounted(initialize);
</script>
<style scoped>
.inventory-workspace :deep(.q-bar) {
  background: #233343;
  color: #edf2f7;
  min-height: 44px;
  padding-inline: 24px;
}
.inventory-shell h1 {
  font-size: 28px;
  font-weight: 600;
  letter-spacing: -0.6px;
}
.inventory-shell :deep(.q-table__container) {
  border-radius: 12px;
  overflow: hidden;
}
.inventory-shell :deep(.q-table thead th) {
  font-size: 11px;
  letter-spacing: 0.5px;
  opacity: 0.7;
}
.inventory-name {
  padding: 0;
  min-height: 24px;
  font-weight: 600;
}
.inventory-device-dialog :deep(.q-bar) {
  background: #233343;
  color: #edf2f7;
}

.inventory-shell {
  max-width: 1500px;
  margin: 0 auto;
}
.inventory-device-dialog {
  width: 1250px;
  max-width: 96vw;
}
.inventory-device-dialog :deep(.q-bar) {
  min-height: 46px;
  padding-inline: 24px;
}
.inventory-device-dialog :deep(.q-card__section) {
  padding: 24px;
}
.inventory-workspace :deep(.q-table tbody tr) {
  cursor: pointer;
}
.inventory-workspace :deep(.q-table tbody td) {
  height: 58px;
}
@media (max-width: 700px) {
  .inventory-device-dialog :deep(.q-card__section) {
    padding: 14px;
  }
}

.inventory-change {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
</style>
