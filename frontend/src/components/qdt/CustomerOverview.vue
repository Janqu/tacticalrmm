<template>
  <section
    class="qdt-overview mx-auto max-w-[1600px] p-6"
    :aria-busy="loading"
  >
    <header class="mb-6 flex flex-wrap items-center justify-between gap-4">
      <div>
        <p class="font-mono text-xs uppercase tracking-widest text-brand">
          Geräte & Monitoring
        </p>
        <h1 class="mt-1 text-2xl font-semibold tracking-tight">
          {{
            scope.site
              ? "Standortübersicht"
              : scope.client
                ? "Kundenübersicht"
                : "Alle Kunden"
          }}
        </h1>
        <p class="mt-1 text-sm text-muted-foreground" role="status">
          {{
            updated
              ? `Aktualisiert ${updated}`
              : "Aktuelle Geräte und Handlungsbedarf"
          }}
        </p>
      </div>
      <div class="flex flex-wrap items-center gap-2">
        <Button variant="outline" size="sm" @click="$emit('snmp')">
          <Router class="h-4 w-4" /> SNMP-Geräte
        </Button>
        <Button variant="ghost" size="sm" :disabled="loading" @click="load">
          <RefreshCw :class="['h-4 w-4', loading && 'animate-spin']" />
          Aktualisieren
        </Button>
      </div>
    </header>

    <div
      v-if="error"
      class="mb-4 rounded-lg border border-destructive/50 bg-destructive/10 p-3 text-sm text-destructive"
      role="alert"
    >
      <AlertCircle class="mr-2 inline h-4 w-4" />
      {{ error }}
    </div>

    <div class="mb-8 grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
      <Card
        v-for="card in cards"
        :key="card.label"
        class="flex flex-col"
      >
        <CardContent class="flex-1">
          <div class="flex items-start justify-between gap-2">
            <p class="text-xs font-medium text-muted-foreground">
              {{ card.label }}
            </p>
            <div
              :class="[
                'flex h-7 w-7 items-center justify-center rounded-md',
                card.bgClass,
              ]"
            >
              <component :is="card.icon" :class="['h-3.5 w-3.5', card.fgClass]" />
            </div>
          </div>
          <div class="mt-2">
            <div v-if="loading" class="h-10 w-16 animate-pulse rounded bg-muted" />
            <div v-else class="text-3xl font-semibold tracking-tight">
              {{ error ? "–" : card.count }}
            </div>
          </div>
        </CardContent>
        <CardFooter class="pt-0">
          <Button
            variant="ghost"
            size="sm"
            class="w-full justify-between"
            :disabled="loading || !!error"
            @click="card.snmp ? $emit('snmp') : $emit('filter', card.filter)"
          >
            <span>{{ card.action }}</span>
            <ArrowRight class="h-3.5 w-3.5" />
          </Button>
        </CardFooter>
      </Card>
    </div>

    <div class="grid gap-6 lg:grid-cols-[minmax(250px,_0.85fr)_minmax(0,_1.4fr)]">
      <!-- Warnings panel -->
      <section aria-labelledby="overview-warnings">
        <h2 class="mb-3 text-sm font-semibold tracking-tight">Handlungsbedarf</h2>
        <Card>
          <CardContent class="divide-y divide-border p-0">
            <button
              v-for="warning in warnings"
              :key="warning.label"
              type="button"
              class="flex w-full items-center gap-3 px-4 py-3 text-left transition-colors hover:bg-muted/50 disabled:cursor-not-allowed disabled:opacity-50"
              :disabled="loading || !!error"
              @click="
                warning.snmp ? $emit('snmp') : $emit('filter', warning.filter)
              "
            >
              <component
                :is="warning.icon"
                :class="[
                  'h-4 w-4 shrink-0',
                  warning.count ? warning.fgClass : 'text-muted-foreground',
                ]"
              />
              <span class="flex-1 text-sm">{{ warning.label }}</span>
              <Badge
                :variant="warning.count ? warning.variant : 'outline'"
                class="font-mono"
              >
                {{ loading || error ? "–" : warning.count }}
              </Badge>
              <ChevronRight class="h-4 w-4 text-muted-foreground" />
            </button>
          </CardContent>
        </Card>
        <p class="mt-2 text-xs text-muted-foreground">
          Agent-Warnungen zählen betroffene Geräte. SNMP zeigt aktivierte Geräte
          ohne aktuelle Erreichbarkeit.
        </p>
      </section>

      <!-- Customers & Sites table -->
      <section aria-labelledby="overview-sites">
        <h2 class="mb-3 text-sm font-semibold tracking-tight">
          Kunden & Standorte
        </h2>
        <Card>
          <CardContent class="space-y-3">
            <div class="relative">
              <Search
                class="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground"
              />
              <input
                v-model="groupSearch"
                type="text"
                placeholder="Kunde oder Standort suchen"
                class="h-9 w-full rounded-md border border-input bg-background pl-8 pr-3 text-sm shadow-xs focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background"
              />
            </div>

            <div class="overflow-hidden rounded-md border border-border">
              <table class="w-full text-sm">
                <thead class="bg-muted/50 text-xs uppercase tracking-wider text-muted-foreground">
                  <tr>
                    <th class="px-3 py-2 text-left font-medium">
                      Kunde / Standort
                    </th>
                    <th class="px-3 py-2 text-right font-medium">Agents</th>
                    <th class="px-3 py-2 text-right font-medium">Offline</th>
                    <th class="px-3 py-2 text-right font-medium">SNMP</th>
                  </tr>
                </thead>
                <tbody class="divide-y divide-border">
                  <tr v-if="error">
                    <td colspan="4" class="px-3 py-6 text-center text-sm text-muted-foreground">
                      <SearchOff class="mx-auto mb-2 h-6 w-6" />
                      Daten derzeit nicht verfügbar.
                    </td>
                  </tr>
                  <tr
                    v-else-if="groups.length === 0"
                  >
                    <td colspan="4" class="px-3 py-6 text-center text-sm text-muted-foreground">
                      <SearchOff class="mx-auto mb-2 h-6 w-6" />
                      Keine sichtbaren Geräte in dieser Auswahl.
                    </td>
                  </tr>
                  <tr
                    v-for="row in filteredGroups"
                    v-else
                    :key="row.key"
                    class="transition-colors hover:bg-muted/30"
                  >
                    <td class="px-3 py-2">
                      <div class="font-medium">{{ row.client }}</div>
                      <div class="text-xs text-muted-foreground">{{ row.site }}</div>
                    </td>
                    <td class="px-3 py-2 text-right font-mono tabular-nums">
                      {{ row.agents }}
                    </td>
                    <td class="px-3 py-2 text-right">
                      <Badge
                        v-if="row.offline"
                        variant="destructive"
                        class="font-mono"
                      >
                        {{ row.offline }}
                      </Badge>
                      <span v-else class="font-mono text-xs text-muted-foreground">0</span>
                    </td>
                    <td class="px-3 py-2 text-right font-mono tabular-nums">
                      {{ row.snmp }}
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
          </CardContent>
        </Card>
      </section>
    </div>
  </section>
</template>

<script setup lang="ts">
import { ref, computed, watch, onBeforeUnmount } from "vue";
import axios from "axios";
import {
  Router,
  RefreshCw,
  AlertCircle,
  ArrowRight,
  ChevronRight,
  Search,
  SearchOff,
  Server,
  CloudOff,
  AlertTriangle,
  CalendarClock,
  RotateCcw,
  Package,
} from "lucide-vue-next";

import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import Button from "@/components/ui/Button.vue";
import Badge from "@/components/ui/Badge.vue";

import { fetchSnmpDevices } from "@/api/qdtSnmp";

const props = defineProps<{
  scope?: Record<string, unknown>;
}>();

defineEmits<{
  filter: [value: string];
  snmp: [];
}>();

const agents = ref<Array<Record<string, unknown>>>([]);
const devices = ref<Array<Record<string, unknown>>>([]);
const loading = ref(false);
const error = ref("");
const updated = ref("");
const groupSearch = ref("");

let version = 0;

onBeforeUnmount(() => {
  version++;
});

async function load() {
  const current = ++version;
  loading.value = true;
  error.value = "";
  try {
    const [response, snmp] = await Promise.all([
      axios.get("/agents/", { params: props.scope ?? {} }),
      fetchSnmpDevices(props.scope ?? {}),
    ]);
    if (current !== version) return;
    agents.value = response.data;
    devices.value = snmp;
    updated.value = new Date().toLocaleTimeString("de-DE");
  } catch {
    if (current === version)
      error.value =
        "Übersicht konnte nicht vollständig geladen werden. Bitte erneut aktualisieren.";
  } finally {
    if (current === version) loading.value = false;
  }
}

watch(
  () => props.scope,
  load,
  { immediate: true, deep: true },
);

const offline = computed(
  () => agents.value.filter((a) => a.status === "offline").length,
);
const failed = computed(
  () => agents.value.filter((a) => a.checks?.has_failing_checks).length,
);
const snmpIssues = computed(
  () =>
    devices.value.filter((d) => d.enabled && d.status !== "online").length,
);

const cards = computed(() => [
  {
    label: "Verwaltete Agents",
    count: agents.value.length,
    icon: Server,
    bgClass: "bg-sky-500/15",
    fgClass: "text-sky-600 dark:text-sky-400",
    action: "Alle Agents öffnen",
    filter: "",
  },
  {
    label: "Offline-Agents",
    count: offline.value,
    icon: CloudOff,
    bgClass: "bg-red-500/15",
    fgClass: "text-red-600 dark:text-red-400",
    action: "Betroffene Agents",
    filter: "is:offline",
  },
  {
    label: "Agents mit Check-Warnungen",
    count: failed.value,
    icon: AlertTriangle,
    bgClass: "bg-amber-500/15",
    fgClass: "text-amber-600 dark:text-amber-400",
    action: "Checks prüfen",
    filter: "is:checksfailing",
  },
  {
    label: "SNMP-Geräte",
    count: devices.value.length,
    icon: Router,
    bgClass: "bg-violet-500/15",
    fgClass: "text-violet-600 dark:text-violet-400",
    action: "Geräte öffnen",
    snmp: true,
  },
]);

const warnings = computed(() => [
  {
    label: "Offline-Agents",
    count: offline.value,
    icon: CloudOff,
    variant: "destructive" as const,
    fgClass: "text-red-600 dark:text-red-400",
    filter: "is:offline",
  },
  {
    label: "Überfällige Agents",
    count: agents.value.filter((a) => a.status === "overdue").length,
    icon: CalendarClock,
    variant: "destructive" as const,
    fgClass: "text-red-600 dark:text-red-400",
    filter: "is:overdue",
  },
  {
    label: "Check-Warnungen / Fehler",
    count: failed.value,
    icon: AlertTriangle,
    variant: "destructive" as const,
    fgClass: "text-red-600 dark:text-red-400",
    filter: "is:checksfailing",
  },
  {
    label: "Updates ausstehend",
    count: agents.value.filter((a) => a.has_patches_pending).length,
    icon: Package,
    variant: "warning" as const,
    fgClass: "text-amber-600 dark:text-amber-400",
    filter: "is:patchespending",
  },
  {
    label: "Neustart erforderlich",
    count: agents.value.filter((a) => a.needs_reboot).length,
    icon: RotateCcw,
    variant: "warning" as const,
    fgClass: "text-amber-600 dark:text-amber-400",
    filter: "is:rebootneeded",
  },
  {
    label: "SNMP offline / ausstehend",
    count: snmpIssues.value,
    icon: Router,
    variant: "warning" as const,
    fgClass: "text-amber-600 dark:text-amber-400",
    snmp: true,
  },
]);

const groups = computed(() => {
  const rows = new Map<string, {
    key: string;
    client: string;
    site: string;
    agents: number;
    offline: number;
    snmp: number;
  }>();
  for (const [items, type] of [
    [agents.value, "agents"] as const,
    [devices.value, "snmp"] as const,
  ]) {
    for (const item of items) {
      const client = item.client_name || "Unbekannter Kunde";
      const site = item.site_name || "Unbekannter Standort";
      const key = JSON.stringify([client, site]);
      if (!rows.has(key))
        rows.set(key, { key, client, site, agents: 0, offline: 0, snmp: 0 });
      const row = rows.get(key)!;
      row[type]++;
      if (type === "agents" && item.status === "offline") row.offline++;
    }
  }
  return [...rows.values()].sort(
    (a, b) =>
      a.client.localeCompare(b.client) || a.site.localeCompare(b.site),
  );
});

const filteredGroups = computed(() => {
  const q = groupSearch.value.toLowerCase();
  if (!q) return groups.value;
  return groups.value.filter(
    (g) =>
      g.client.toLowerCase().includes(q) || g.site.toLowerCase().includes(q),
  );
});
</script>