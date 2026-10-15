<template>
  <section class="rounded-md border border-orange-500/30 bg-background" aria-label="Proxmox-Gäste">
    <div class="flex flex-wrap items-center justify-between gap-2 border-b p-3">
      <div>
        <h3 class="flex items-center gap-2 text-sm font-semibold">
          <Layers class="h-4 w-4 text-orange-600" aria-hidden="true" />
          Proxmox VE {{ info.version }} · {{ info.node }}
        </h3>
        <p class="mt-1 text-xs text-muted-foreground">
          {{ info.vms }} VMs · {{ info.containers }} LXC · Erfasst: {{ collectedAt }}
        </p>
      </div>
      <span v-if="hostStatus !== 'online'" class="text-xs text-amber-700 dark:text-amber-400">Host offline – letzter bekannter Stand</span>
      <span v-else class="text-xs text-muted-foreground">Stand der letzten Inventarisierung</span>
    </div>
    <div v-if="info.errors?.length" role="status" class="border-b p-3 text-xs text-amber-700 dark:text-amber-400">
      Inventarisierung unvollständig:
      <ul class="list-disc pl-4"><li v-for="(error, index) in info.errors" :key="index">{{ error }}</li></ul>
    </div>
    <div class="max-h-80 overflow-auto">
      <table class="w-full text-sm">
        <caption class="sr-only">Lokale virtuelle Maschinen und LXC-Container des Proxmox-Hosts</caption>
        <thead class="sticky top-0 bg-muted text-xs text-muted-foreground">
          <tr>
            <th scope="col" class="px-3 py-2 text-left">Typ / ID</th>
            <th scope="col" class="px-3 py-2 text-left">Name</th>
            <th scope="col" class="px-3 py-2 text-left">Status</th>
            <th scope="col" class="px-3 py-2 text-right">CPU / vCPUs</th>
            <th scope="col" class="px-3 py-2 text-right">RAM belegt / zugewiesen</th>
            <th scope="col" class="px-3 py-2 text-right">Disk-Kapazität</th>
          </tr>
        </thead>
        <tbody class="divide-y">
          <tr v-if="!info.guests.length">
            <td colspan="6" class="p-5 text-center text-muted-foreground">
              {{ info.errors?.length ? 'Gästeliste nicht verfügbar.' : 'Keine lokalen VMs oder LXC vorhanden.' }}
            </td>
          </tr>
          <tr v-for="guest in info.guests" :key="`${guest.type}/${guest.vmid}`" class="hover:bg-muted/30">
            <td class="whitespace-nowrap px-3 py-2">{{ guest.type === 'qemu' ? 'VM' : 'LXC' }} {{ guest.vmid }}</td>
            <td class="px-3 py-2 font-medium">{{ guest.name || '—' }} <span v-if="guest.template" class="text-xs text-muted-foreground">Vorlage</span></td>
            <td class="px-3 py-2">
              <Badge :variant="guest.status === 'running' ? 'success' : 'secondary'">{{ statusLabel(guest.status) }}</Badge>
            </td>
            <td class="whitespace-nowrap px-3 py-2 text-right">{{ guest.status === 'running' ? `${(guest.cpu * 100).toFixed(1)} %` : '—' }} / {{ guest.cpus || '—' }}</td>
            <td class="whitespace-nowrap px-3 py-2 text-right">{{ bytes(guest.mem) }} / {{ bytes(guest.maxmem) }}</td>
            <td class="whitespace-nowrap px-3 py-2 text-right">{{ bytes(guest.maxdisk) }}</td>
          </tr>
        </tbody>
      </table>
    </div>
  </section>
</template>

<script setup>
import { computed } from "vue";
import { Layers } from "lucide-vue-next";
import { bytes2Human as bytes } from "@/utils/format";
import Badge from "@/components/ui/Badge.vue";

const props = defineProps({
  info: { type: Object, required: true },
  hostStatus: { type: String, default: "offline" },
});
const collectedAt = computed(() => new Date(props.info.collected_at).toLocaleString("de-DE"));
function statusLabel(status) {
  return { running: "Läuft", stopped: "Gestoppt", paused: "Pausiert", suspended: "Suspendiert" }[status] || status || "Unbekannt";
}
</script>
