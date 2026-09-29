<template>
  <div class="space-y-6">
    <!-- Header -->
    <div class="flex flex-wrap items-start justify-between gap-3">
      <div>
        <h3 class="text-base font-semibold tracking-tight">
          Interfaces &amp; PoE
        </h3>
        <p class="text-sm text-muted-foreground">
          {{ ports.length }} Interfaces ·
          {{ ports.filter((p) => p.oper_status === 1).length }} verbunden
        </p>
      </div>
      <Badge variant="outline" class="font-mono">
        {{
          snapshot.collected_at
            ? new Date(snapshot.collected_at).toLocaleString("de-DE")
            : "Noch keine Portabfrage"
        }}
      </Badge>
    </div>

    <!-- Warning banner -->
    <div
      v-if="snapshot.incomplete || device.status !== 'online'"
      class="flex items-start gap-2 rounded-md border border-amber-500/40 bg-amber-500/10 p-3 text-sm text-amber-700 dark:text-amber-400"
    >
      <AlertTriangle class="mt-0.5 h-4 w-4 shrink-0" />
      <p>
        {{
          device.status !== "online"
            ? "Gerät nicht online. Angezeigt wird die letzte Portabfrage."
            : "Abfrage unvollständig. Fehlende Werte sind unbekannt."
        }}
      </p>
    </div>

    <p class="text-xs text-muted-foreground">
      Physische und logische Interfaces laut Switch. Traffic, Fehler und
      verworfene Pakete sind kumulierte Zähler, keine aktuellen Übertragungsraten.
    </p>

    <!-- Port grid -->
    <div class="grid gap-2" style="grid-template-columns: repeat(auto-fill, minmax(92px, 1fr))">
      <div
        v-for="port in ports"
        :key="port.index"
        :class="[
          'flex flex-col items-center gap-1 rounded-md border p-3 text-center',
          port.oper_status === 1
            ? 'border-emerald-500/50 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400'
            : 'border-border bg-card text-muted-foreground',
        ]"
        :title="`${port.alias || port.name} · Index ${port.index}`"
      >
        <Network class="h-5 w-5" />
        <strong class="font-mono text-xs">{{ port.name || port.index }}</strong>
        <span class="text-[10px]">{{ state(port.oper_status) }}</span>
      </div>
    </div>

    <!-- Interfaces table -->
    <div class="overflow-hidden rounded-md border border-border">
      <table class="w-full text-sm">
        <thead class="bg-muted/50 text-xs uppercase tracking-wider text-muted-foreground">
          <tr>
            <th
              v-for="col in columns"
              :key="col.name"
              class="px-3 py-2 text-left font-medium"
            >
              {{ col.label }}
            </th>
          </tr>
        </thead>
        <tbody class="divide-y divide-border">
          <tr v-if="ports.length === 0">
            <td
              :colspan="columns.length"
              class="px-3 py-6 text-center text-sm text-muted-foreground"
            >
              Keine Interface-Daten gemeldet
            </td>
          </tr>
          <tr
            v-for="port in ports"
            :key="port.index"
            class="transition-colors hover:bg-muted/30"
          >
            <td class="px-3 py-2 font-mono tabular-nums">{{ port.index }}</td>
            <td class="px-3 py-2">{{ port.name }}</td>
            <td class="px-3 py-2">{{ port.alias }}</td>
            <td class="px-3 py-2 font-mono text-xs">{{ port.if_type }}</td>
            <td class="px-3 py-2">
              <Badge
                :variant="port.admin_status === 1 ? 'success' : 'outline'"
                class="font-mono"
              >
                {{ adminLabel(port.admin_status) }}
              </Badge>
            </td>
            <td class="px-3 py-2">
              <Badge
                :variant="port.oper_status === 1 ? 'success' : 'destructive'"
                class="font-mono"
              >
                {{ state(port.oper_status) }}
              </Badge>
            </td>
            <td class="px-3 py-2 font-mono tabular-nums text-right">
              {{ port.speed_mbps > 0 ? port.speed_mbps.toLocaleString("de-DE") : "—" }}
            </td>
            <td
              v-for="col in counterCols"
              :key="col.name"
              class="px-3 py-2 font-mono tabular-nums text-right"
            >
              {{ count(port[col.name]) }}
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <!-- PoE section -->
    <Separator />
    <div>
      <h3 class="text-base font-semibold tracking-tight">PoE</h3>
      <p class="mt-1 text-xs text-muted-foreground">
        PSE-Gruppe und PSE-Port sind die gemeldeten PoE-Adressen; sie müssen nicht
        dem Interface-Index entsprechen.
      </p>
    </div>

    <div v-if="snapshot.poe_power?.length" class="flex flex-wrap gap-2">
      <Badge
        v-for="group in snapshot.poe_power"
        :key="group.group"
        variant="outline"
        class="gap-1.5"
      >
        <Zap class="h-3 w-3" /> Gruppe {{ group.group }}: {{ group.watts }} W
      </Badge>
    </div>

    <div v-if="snapshot.poe_ports?.length" class="overflow-hidden rounded-md border border-border">
      <table class="w-full text-sm">
        <thead class="bg-muted/50 text-xs uppercase tracking-wider text-muted-foreground">
          <tr>
            <th class="px-3 py-2 text-left font-medium">PSE-Gruppe</th>
            <th class="px-3 py-2 text-left font-medium">PSE-Port</th>
            <th class="px-3 py-2 text-left font-medium">Versorgung</th>
          </tr>
        </thead>
        <tbody class="divide-y divide-border">
          <tr v-for="p in snapshot.poe_ports" :key="`${p.group}/${p.port}`">
            <td class="px-3 py-2 font-mono tabular-nums">{{ p.group }}</td>
            <td class="px-3 py-2 font-mono tabular-nums">{{ p.port }}</td>
            <td class="px-3 py-2">{{ poeLabel(p.status) }}</td>
          </tr>
        </tbody>
      </table>
    </div>
    <p v-else class="text-xs text-muted-foreground">
      Keine standardisierten PoE-Portwerte gemeldet. Verfügbarkeit hängt von
      Modell und Firmware ab.
    </p>
  </div>
</template>

<script setup lang="ts">
import { computed } from "vue";
import { Network, Zap, AlertTriangle } from "lucide-vue-next";
import Badge from "@/components/ui/Badge.vue";
import Separator from "@/components/ui/Separator.vue";

const props = defineProps<{
  device: {
    status: string;
    switch_snapshot?: SwitchSnapshot;
  };
}>();

interface SwitchSnapshot {
  collected_at?: string;
  incomplete?: boolean;
  ports?: Array<{
    index: number;
    name?: string;
    alias?: string;
    if_type?: string;
    admin_status?: number;
    oper_status?: number;
    speed_mbps?: number;
    [k: string]: unknown;
  }>;
  poe_power?: Array<{ group: number; watts: number }>;
  poe_ports?: Array<{ group: number; port: number; status: number }>;
}

const OPER_STATES: Record<number, string> = {
  1: "Verbunden",
  2: "Getrennt",
  3: "Test",
  4: "Unbekannt",
  5: "Ruhend",
  6: "Fehlt",
  7: "Unterverbindung getrennt",
};

const ADMIN_STATES: Record<number, string> = {
  1: "Aktiv",
  2: "Deaktiviert",
  3: "Test",
};

const POE_STATES: Record<number, string> = {
  1: "Deaktiviert",
  2: "Sucht Gerät",
  3: "Versorgt",
  4: "Fehler",
  5: "Test",
  6: "Sonstiger Fehler",
};

const COUNTER_FIELDS = [
  { name: "in_octets", label: "RX Bytes" },
  { name: "out_octets", label: "TX Bytes" },
  { name: "in_errors", label: "RX Fehler" },
  { name: "out_errors", label: "TX Fehler" },
  { name: "in_discards", label: "RX verworfen" },
  { name: "out_discards", label: "TX verworfen" },
];

function state(value: number): string {
  return OPER_STATES[value] ?? "Unbekannt";
}
function adminLabel(value: number): string {
  return ADMIN_STATES[value] ?? "—";
}
function poeLabel(value: number): string {
  return POE_STATES[value] ?? "—";
}
function count(value: unknown): string {
  if (value === undefined) return "—";
  try {
    return BigInt(value as bigint | number).toLocaleString("de-DE");
  } catch {
    return String(value);
  }
}

const snapshot = computed(() => props.device.switch_snapshot ?? {});
const ports = computed(() => snapshot.value.ports ?? []);

const columns = [
  { name: "index", label: "Index" },
  { name: "name", label: "Interface" },
  { name: "alias", label: "Beschreibung" },
  { name: "if_type", label: "Typ (IANA)" },
  { name: "admin", label: "Admin" },
  { name: "oper", label: "Link" },
  { name: "speed", label: "Mbit/s" },
  ...COUNTER_FIELDS.map((c) => ({ name: c.name, label: c.label })),
];

const counterCols = COUNTER_FIELDS;
</script>