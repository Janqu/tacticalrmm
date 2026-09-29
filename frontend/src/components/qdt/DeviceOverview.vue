<template>
  <section class="device-view space-y-6">
    <header
      class="flex flex-wrap items-start justify-between gap-4 rounded-lg border border-border bg-card p-4"
    >
      <div class="flex items-start gap-3">
        <div
          class="flex h-12 w-12 shrink-0 items-center justify-center rounded-lg bg-brand/15 text-brand"
        >
          <component :is="iconComponent" class="h-6 w-6" />
        </div>
        <div class="min-w-0 space-y-1">
          <p class="font-mono text-xs uppercase tracking-wider text-muted-foreground">
            {{ asset.inventory_number }} · {{ categoryLabel }}
          </p>
          <h2 class="text-xl font-semibold tracking-tight">
            {{ asset.name || "Neue Geräteakte" }}
          </h2>
          <p class="text-sm text-muted-foreground">
            {{ asset.client_name || "Kunde nicht zugeordnet" }} /
            {{ asset.site_name || "Standort nicht zugeordnet" }}
          </p>
        </div>
      </div>

      <div class="flex flex-wrap items-center gap-2">
        <Button
          v-if="asset.agent_id"
          variant="outline"
          size="sm"
          :href="`/agents/${encodeURIComponent(asset.agent_id)}`"
          target="_blank"
          rel="noopener"
          as="a"
        >
          <ExternalLink class="h-4 w-4" /> Agent öffnen
        </Button>
        <Badge :variant="statusBadgeVariant" class="px-2.5">
          <span
            :class="[
              'mr-1.5 inline-block h-1.5 w-1.5 rounded-full',
              statusDotClass,
            ]"
          />
          {{ statusLabel }}
        </Badge>
        <span class="text-sm text-muted-foreground">{{ stateLabel }}</span>
      </div>
    </header>

    <div
      class="grid gap-3 rounded-lg border border-border bg-card p-4 sm:grid-cols-2 lg:grid-cols-4"
    >
      <div
        v-for="item in highlights"
        :key="item.label"
        class="space-y-1"
      >
        <p class="text-xs uppercase tracking-wider text-muted-foreground">
          {{ item.label }}
        </p>
        <p class="font-mono text-xl font-semibold tabular-nums">
          {{ displayValue(item.value) }}
        </p>
      </div>
    </div>
    <q-tabs
      v-model="active"
      dense
      no-caps
      align="left"
      inline-label
      class="device-nav"
      active-color="primary"
      outside-arrows
      mobile-arrows
    >
      <q-tab name="overview" label="Überblick" icon="dashboard" />
      <q-tab name="all" label="Alle Daten" icon="view_list" />
      <q-tab
        v-for="category in categories"
        :key="category"
        :name="category"
        :label="category"
      />
      <q-tab name="attachments" label="Dokumente & Bilder" icon="attach_file" />
      <q-tab name="report" label="Gerätereport" icon="description" />
    </q-tabs>
    <div v-if="active === 'overview'" class="device-overview-grid">
      <section
        v-for="section in maintained"
        :key="section.name"
        class="device-section"
      >
        <h3>{{ section.name }}</h3>
        <dl>
          <template v-for="row in section.rows" :key="row.label"
            ><dt>{{ row.label }}</dt>
            <dd>{{ row.value }}</dd></template
          >
        </dl>
      </section>
      <section class="device-section">
        <h3>Technisches Inventar</h3>
        <p>
          Die zuletzt vom Gerät gemeldeten Informationen, nach Bereich geordnet.
        </p>
        <div class="device-shortcuts">
          <q-btn
            v-for="category in categories"
            :key="category"
            outline
            no-caps
            :label="category"
            @click="active = category"
          />
        </div>
        <p v-if="!groups.length">
          Keine technische Quelle verknüpft. Stammdaten und Zusatzangaben können
          unabhängig davon gepflegt werden.
        </p>
        <p class="device-note">
          {{
            asset.detected?.Datenstand ||
            "Letzter Kontakt ist kein Inventarzeitstempel. Fehlende Angaben bleiben unbekannt."
          }}
        </p>
      </section>
    </div>
    <div v-else-if="active === 'attachments'">
      <AssetAttachments :asset-id="asset.id" :can-manage="canManage" />
    </div>
    <div v-else-if="active === 'report'">
      <div class="device-report-actions">
        <p>
          Vollständige Geräteakte – unabhängig von Suche und Bereichsfilter.
          Änderungen vor dem Export speichern.
        </p>
        <UiButton variant="default" @click="printReport"><Printer class="h-4 w-4" />Drucken / als PDF speichern</UiButton>
      </div>
      <article ref="reportContent" class="device-report">
        <header>
          <small>GERÄTEINVENTAR · {{ reportDate }}</small>
          <h1>{{ asset.name }}</h1>
          <p>
            {{ asset.inventory_number }} · {{ asset.client_name }} /
            {{ asset.site_name }}
          </p>
        </header>
        <p>{{ categoryLabel }} · {{ stateLabel }} · {{ statusLabel }}</p>
        <section
          v-for="section in [...maintained, ...groups]"
          :key="section.name"
        >
          <h2>{{ section.name }}</h2>
          <table>
            <tbody>
              <tr v-for="row in section.rows" :key="row.label">
                <th>{{ row.label }}</th>
                <td>{{ row.value }}</td>
              </tr>
            </tbody>
          </table>
        </section>
        <footer>
          <p>
            {{
              asset.detected?.Datenstand ||
              "Zuletzt gemeldete Daten; kein Live-Scan. Fehlende Angaben sind unbekannt."
            }}
          </p>
          <p>
            Der Report enthält die geöffnete Geräteakte und technische
            Momentaufnahme. Der Änderungsverlauf ist separat in der Geräteakte
            verfügbar.
          </p>
        </footer>
      </article>
    </div>
    <div v-else>
      <div class="device-filter">
        <q-input
          v-model="search"
          outlined
          dense
          clearable
          label="In diesem Bereich suchen"
          class="device-search"
          ><template #prepend><Search /></template></q-input
        ><q-toggle v-model="hideUnknown" label="Nur vorhandene Werte" />
      </div>
      <div class="device-data-grid">
        <section
          v-for="group in visibleGroups"
          :key="group.name"
          class="device-section"
        >
          <h3>{{ group.name }}</h3>
          <dl>
            <template v-for="row in group.rows" :key="row.label"
              ><dt>{{ row.label }}</dt>
              <dd>{{ row.value }}</dd></template
            >
          </dl>
        </section>
      </div>
      <p v-if="!visibleGroups.length" class="device-empty">
        Keine Angaben für diese Auswahl. Suche oder Wertefilter anpassen.
      </p>
    </div>
  </section>
</template>
<script setup>
import { computed, onBeforeUnmount, ref } from "vue";
import { Printer, Server, Router, Monitor, Smartphone, Battery, HardDrive, Computer, ExternalLink, Search } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;;
import AssetAttachments from "./AssetAttachments.vue";
import Button from "@/components/ui/Button.vue";
import Badge from "@/components/ui/Badge.vue";
import { displayValue, technicalGroups } from "../../utils/inventoryView.mjs";
const props = defineProps({
  canManage: Boolean,
  asset: { type: Object, required: true },
  categoryLabel: { type: String, default: "" },
  stateLabel: { type: String, default: "" },
});
const active = ref("overview"),
  search = ref(""),
  hideUnknown = ref(false),
  reportContent = ref(null);
const reportDate = new Date().toLocaleString("de-DE");
const groups = computed(() => technicalGroups(props.asset.detected));
const categories = computed(() =>
  ["System", "Hardware", "Netzwerk", "Speicher", "Weitere"].filter((c) =>
    groups.value.some((g) => g.category === c),
  ),
);
const visibleGroups = computed(() =>
  groups.value
    .filter((g) => active.value === "all" || g.category === active.value)
    .map((g) => ({
      ...g,
      rows: g.rows.filter(
        (r) =>
          (!hideUnknown.value || r.value !== "Unbekannt") &&
          `${g.name} ${r.label} ${r.value}`
            .toLocaleLowerCase()
            .includes((search.value || "").toLocaleLowerCase()),
      ),
    }))
    .filter((g) => g.rows.length),
);
const iconComponent = computed(
  () =>
    ({
      printer: Printer,
      server: Server,
      network: Router,
      display: Monitor,
      phone: Smartphone,
      ups: Battery,
      nas: HardDrive,
    })[props.asset.category] || Computer,
);
const statusLabel = computed(
  () =>
    ({ online: "Online", offline: "Offline", overdue: "Überfällig" })[
      props.asset.detected?.status
    ] || "Status unbekannt",
);
const statusBadgeVariant = computed(
  () =>
    ({ online: "success", offline: "outline", overdue: "warning" })[
      props.asset.detected?.status
    ] || ("outline" as const),
);
const statusDotClass = computed(() =>
  props.asset.detected?.status === "online"
    ? "bg-emerald-500"
    : props.asset.detected?.status === "overdue"
      ? "bg-amber-500"
      : "bg-muted-foreground",
);
const highlights = computed(() => [
  {
    label: "Modell",
    value: props.asset.model_name || props.asset.detected?.model,
  },
  { label: "Betriebssystem", value: props.asset.detected?.os },
  {
    label: "Arbeitsspeicher",
    value: props.asset.detected?.ram_gb
      ? `${props.asset.detected.ram_gb} GB`
      : null,
  },
  { label: "Verantwortlich", value: props.asset.assigned_to },
]);
const maintained = computed(() =>
  [
    {
      name: "Zuordnung & Stammdaten",
      rows: [
        ["Inventarnummer", props.asset.inventory_number],
        ["Name", props.asset.name],
        ["Kunde", props.asset.client_name],
        ["Standort", props.asset.site_name],
        ["Kategorie", props.categoryLabel],
        ["Lebenszyklus", props.stateLabel],
        ["Modellprofil", props.asset.profile_name],
        ["Hersteller", props.asset.manufacturer],
        ["Modell", props.asset.model_name],
        ["Seriennummer", props.asset.serial_number],
        ["Raum / Rack", props.asset.location],
        ["Verantwortlich", props.asset.assigned_to],
      ],
    },
    {
      name: "Kauf & Wartung",
      rows: [
        ["Lieferant", props.asset.supplier],
        ["Kaufdatum", props.asset.purchase_date],
        ["Kaufpreis (EUR)", props.asset.purchase_price],
        ["Garantie bis", props.asset.warranty_until],
        ["Nächste Wartung", props.asset.maintenance_due],
        ["Dokumentation", props.asset.documentation_url],
      ],
    },
    {
      name: "Zusatzangaben & Notizen",
      rows: [
        ...Object.entries(
          props.asset.effective_attributes || props.asset.attributes || {},
        ),
        ["Notizen", props.asset.notes],
      ],
    },
  ].map((s) => ({
    ...s,
    rows: s.rows.map(([label, value]) => ({
      label,
      value: displayValue(value),
    })),
  })),
);
let frame, timer;
function cleanupPrint() {
  clearTimeout(timer);
  frame?.remove();
  frame = null;
}
function printReport() {
  cleanupPrint();
  frame = document.createElement("iframe");
  frame.title = "Gerätereport drucken";
  frame.style.cssText = "position:fixed;width:0;height:0;border:0";
  document.body.appendChild(frame);
  const doc = frame.contentDocument,
    style = doc.createElement("style");
  style.textContent =
    "@page{size:A4;margin:16mm}body{font:11px Arial,sans-serif;color:#202a35}h1{font-size:28px}h2{font-size:15px;margin-top:24px;break-after:avoid}table{width:100%;border-collapse:collapse;table-layout:fixed}th,td{text-align:left;vertical-align:top;padding:7px;border-bottom:1px solid #ddd;overflow-wrap:anywhere;white-space:pre-wrap}th{width:38%}tr{break-inside:avoid}footer{margin-top:25px;color:#586574}";
  doc.head.appendChild(style);
  doc.title = `Geräteakte ${props.asset.inventory_number}`;
  doc.body.appendChild(reportContent.value.cloneNode(true));
  frame.contentWindow.addEventListener("afterprint", cleanupPrint, {
    once: true,
  });
  frame.contentWindow.focus();
  frame.contentWindow.print();
  timer = setTimeout(cleanupPrint, 60000);
}
onBeforeUnmount(cleanupPrint);
</script>
<style scoped>
.device-view {
  --line: rgba(125, 140, 160, 0.24);
  --surface: rgba(125, 140, 160, 0.055);
  font-variant-numeric: tabular-nums;
}
.device-heading {
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: 14px;
  margin-bottom: 22px;
  padding: 24px !important;
  border-left: 4px solid var(--q-primary);
  display: flex;
  align-items: center;
  gap: 20px;
  padding: 12px 0 25px;
}
.device-symbol {
  padding: 18px;
  border-radius: 14px;
  background: var(--surface);
  color: var(--q-primary);
}
.device-identity {
  flex: 1;
  min-width: 0;
}
.device-heading h2 {
  font-size: 28px;
  line-height: 1.2;
  letter-spacing: -0.7px;
  margin: 6px 0;
  overflow-wrap: anywhere;
}
.device-eyebrow {
  font-size: 12px;
  letter-spacing: 0.6px;
  opacity: 0.65;
}
.device-heading p {
  margin: 0;
  opacity: 0.65;
}
.device-status {
  display: grid;
  gap: 8px;
  justify-items: end;
  font-size: 12px;
}
.device-metrics {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  border-block: 1px solid var(--line);
  margin-bottom: 20px;
}
.device-metrics > div {
  padding: 18px 14px;
  border-right: 1px solid var(--line);
}
.device-metrics > div:last-child {
  border: 0;
}
.device-metrics span {
  display: block;
  font-size: 12px;
  opacity: 0.65;
  margin-bottom: 8px;
}
.device-metrics strong {
  line-height: 1.5;
  font-size: 15px;
  font-weight: 600;
  overflow-wrap: anywhere;
}
.device-nav {
  background: var(--surface);
  border-radius: 10px;
  padding: 5px;
  border-bottom: 1px solid var(--line);
  margin-bottom: 24px;
}
.device-overview-grid,
.device-data-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 20px;
  align-items: start;
}
.device-section {
  border: 1px solid var(--line);
  background: var(--surface);
  padding: 22px;
  border-radius: 10px;
}
.device-section h3 {
  font-size: 16px;
  font-weight: 600;
  line-height: 1.4;
  margin: 0 0 18px;
}
.device-section dl {
  display: grid;
  grid-template-columns: minmax(110px, 0.85fr) minmax(0, 1.15fr);
  margin: 0;
  gap: 0 20px;
  font-size: 13px;
}
.device-section dt,
.device-section dd {
  padding: 9px 0;
  border-bottom: 1px solid var(--line);
  overflow-wrap: anywhere;
  white-space: pre-wrap;
}
.device-section dt {
  opacity: 0.65;
}
.device-section dd {
  margin: 0;
}
.device-shortcuts {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
}
.device-note {
  font-size: 12px;
  opacity: 0.65;
  margin: 22px 0 0;
}
.device-filter {
  display: flex;
  gap: 20px;
  align-items: center;
  margin-bottom: 20px;
}
.device-search {
  flex: 1;
}
.device-empty {
  padding: 32px;
  text-align: center;
  opacity: 0.65;
}
.device-report-actions {
  display: flex;
  gap: 20px;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 20px;
}
.device-report-actions p {
  font-size: 12px;
  max-width: 60ch;
  margin: 0;
}
.device-report {
  background: #fff;
  color: #202a35;
  padding: 36px;
  max-width: 900px;
  margin: auto;
  border: 1px solid #dce2e8;
}
.device-report h1 {
  font-size: 30px;
  line-height: 1.2;
  margin: 12px 0;
}
.device-report h2 {
  font-size: 17px;
  line-height: 1.4;
  margin: 28px 0 10px;
}
.device-report table {
  border-collapse: collapse;
  width: 100%;
  table-layout: fixed;
  font-size: 12px;
}
.device-report th,
.device-report td {
  text-align: left;
  padding: 9px;
  vertical-align: top;
  border-bottom: 1px solid #dce2e8;
  overflow-wrap: anywhere;
  white-space: pre-wrap;
}
.device-report th {
  width: 38%;
}
.device-report footer {
  font-size: 11px;
  margin-top: 28px;
  color: #647080;
}
.device-nav :deep(.q-tab--active) {
  background: rgba(80, 130, 180, 0.12);
  border-radius: 7px;
}
.device-nav :deep(.q-tab__indicator) {
  display: none;
}
.device-section h3 {
  display: flex;
  align-items: center;
  gap: 10px;
}
.device-section h3::before {
  content: "";
  width: 4px;
  height: 16px;
  border-radius: 2px;
  background: var(--q-primary);
  opacity: 0.7;
}
@media (max-width: 700px) {
  .device-heading {
    background: var(--surface);
    border: 1px solid var(--line);
    border-radius: 14px;
    margin-bottom: 22px;
    padding: 24px !important;
    border-left: 4px solid var(--q-primary);
    gap: 12px;
    flex-wrap: wrap;
  }
  .device-symbol {
    padding: 12px;
  }
  .device-heading h2 {
    font-size: 23px;
  }
  .device-metrics {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .device-overview-grid,
  .device-data-grid {
    grid-template-columns: 1fr;
  }
  .device-filter,
  .device-report-actions {
    align-items: stretch;
    flex-direction: column;
  }
  .device-section {
    border: 1px solid var(--line);
    padding: 16px;
  }
  .device-report {
    padding: 16px;
  }
  .device-status {
    justify-items: start;
  }
  .device-section dl {
    gap: 0 12px;
  }
}
</style>
