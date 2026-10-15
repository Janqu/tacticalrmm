<template>
  <div v-if="agentPlatform.toLowerCase() !== 'windows'" class="p-2">
    Only supported for Windows agents at this time
  </div>
  <div v-else>
    <div class="row items-center q-gutter-sm q-mb-sm">
      <UiButton variant="ghost" size="icon" aria-label="refresh" @click="loadDevices">
        <RefreshCw class="h-4 w-4" />
      </UiButton>
      <UiButton variant="ghost" size="sm" :disabled="busy" @click="bulkAction('disable_all')">
        USB ausschalten
      </UiButton>
      <UiButton variant="ghost" size="sm" :disabled="busy" @click="bulkAction('enable_all')">
        USB erlauben
      </UiButton>
      <UiButton variant="ghost" size="sm" :disabled="busy" @click="enforcePolicy">
        Policy erneut anwenden
      </UiButton>
      <div class="text-caption text-grey-7">
        Standard:
        <span :class="policy.default_allowed ? 'text-positive' : 'text-negative'">
          {{ policy.default_allowed ? "USB erlaubt" : "USB gesperrt" }}
        </span>
        · {{ stats.allowed }} erlaubt · {{ stats.policyBlocked }} per Policy gesperrt · {{ stats.total }} gesamt
      </div>
      <div class="flex-1 min-w-0" />
      <q-toggle
        v-if="writeProtectable"
        :model-value="writeProtect"
        dense
        label="Schreibschutz"
        :disable="busy"
        @update:model-value="setWriteProtect"
      />
      <q-toggle v-model="storageOnly" dense label="Nur Speicher" />
      <q-toggle v-model="hideProtected" dense label="Hubs/HID ausblenden" />
      <q-input v-model="filter" outlined label="Suche" dense clearable>
        <template v-slot:prepend>
          <Search />
        </template>
      </q-input>
    </div>

    <q-banner v-if="offline" dense rounded class="bg-warning text-dark q-mb-sm">
      <span class="text-weight-bold">Agent offline.</span>
      Angezeigt wird der letzte gespeicherte Stand<span v-if="reportedAt">
        vom {{ formatDate(reportedAt) }}</span
      >. Geräte und Policy können veraltet sein, Aktionen sind erst nach Rückkehr des Agents
      möglich.
    </q-banner>

    <div v-if="errorMessage" class="text-negative q-mb-sm">{{ errorMessage }}</div>

    <q-expansion-item dense icon="rule" :label="`Policy-Regeln (${ruleCount})`" class="q-mb-sm">
      <div class="q-pa-sm">
        <div class="text-caption text-grey-7 q-mb-sm">
          Standardverhalten:
          <span :class="policy.default_allowed ? 'text-positive' : 'text-negative'">
            {{ policy.default_allowed ? "USB erlaubt" : "USB gesperrt" }}
          </span>
        </div>
        <div v-for="group in ruleGroups" :key="group.key" class="q-mb-md">
          <div class="text-weight-medium">{{ group.label }}</div>
          <div v-if="!group.rules.length" class="text-grey-6">Keine Regel</div>
          <q-chip
            v-for="rule in group.rules"
            :key="rule"
            dense
            :removable="!busy"
            :color="group.color"
            text-color="white"
            @remove="removeRule(group, rule)"
          >
            {{ rule }}
          </q-chip>
          <div class="row items-center q-gutter-sm q-mt-xs">
            <q-input
              v-model="newRule[group.key]"
              dense
              outlined
              :label="group.placeholder"
              :disable="busy"
              style="min-width: 280px"
              @keyup.enter="addRule(group)"
            />
            <UiButton variant="ghost" size="sm" :disabled="busy" @click="addRule(group)">
              Regel hinzufügen
            </UiButton>
          </div>
        </div>
        <div class="text-caption text-grey-7">
          Eine Regel ohne Backslash, z. B. <code>VID_0951&amp;PID_1666</code>, trifft als
          Teilstring und gilt damit für ein ganzes Gerätemodell statt nur für eine Seriennummer.
          <code>*</code> wirkt als Platzhalter für alle Geräte. Maximal 255 Zeichen, keine Kommas,
          Semikolons oder Zeilenumbrüche.
        </div>
      </div>
    </q-expansion-item>

    <q-expansion-item
      dense
      icon="history"
      label="Ereignis-Historie"
      class="q-mb-sm"
      @before-show="loadEvents"
    >
      <div class="q-pa-sm">
        <div v-if="eventsLoading" class="text-grey-6">Lade Ereignisse …</div>
        <div v-else-if="eventsError" class="text-negative">{{ eventsError }}</div>
        <div v-else-if="!events.length" class="text-grey-6">Keine Ereignisse aufgezeichnet.</div>
        <q-markup-table v-else dense flat bordered>
          <thead>
            <tr>
              <th class="text-left">Zeit</th>
              <th class="text-left">Aktion</th>
              <th class="text-left">Gerät</th>
              <th class="text-left">Port</th>
              <th class="text-left">Policy</th>
              <th class="text-left">Fehler</th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="event in events"
              :key="event.id"
              :class="event.action === 'blocked' ? 'text-weight-bold' : ''"
            >
              <td>{{ formatDate(event.created_at) }}</td>
              <td>
                <q-badge :color="eventColor(event.action)">
                  {{ eventLabel(event.action) }}
                </q-badge>
              </td>
              <td>
                {{ event.name || event.instance_id || "-" }}
                <q-badge v-if="event.storage" color="primary" class="q-ml-xs">Speicher</q-badge>
              </td>
              <td>{{ event.port_key || "-" }}</td>
              <td>
                <q-badge :color="event.allowed ? 'positive' : 'negative'">
                  {{ event.allowed ? "Erlaubt" : "Gesperrt" }}
                </q-badge>
              </td>
              <td class="text-negative">{{ event.errormsg }}</td>
            </tr>
          </tbody>
        </q-markup-table>
      </div>
    </q-expansion-item>

    <q-table
      dense
      :table-class="{
        'table-bgcolor': !$q.dark.isActive,
        'table-bgcolor-dark': $q.dark.isActive,
      }"
      class="remote-bg-tbl-sticky"
      :style="{ 'max-height': `${$q.screen.height - 220}px` }"
      :rows="filteredDevices"
      :columns="columns"
      :pagination="{ rowsPerPage: 0, sortBy: 'storage', descending: true }"
      :filter="filter"
      row-key="instance_id"
      binary-state-sort
      :rows-per-page-options="[0]"
      :loading="loading"
    >
      <template v-slot:body="props">
        <q-tr :props="props">
          <q-menu context-menu auto-close>
            <q-list dense style="min-width: 180px">
              <q-item
                clickable
                :disable="busy || props.row.enabled"
                @click="deviceAction(props.row, 'enable')"
              >
                <q-item-section>Jetzt freischalten</q-item-section>
              </q-item>
              <q-item
                clickable
                :disable="busy || !props.row.enabled"
                @click="deviceAction(props.row, 'disable')"
              >
                <q-item-section>Jetzt sperren</q-item-section>
              </q-item>
              <q-separator />
              <q-item clickable :disable="busy" @click="deviceAction(props.row, 'allow_device')">
                <q-item-section>Gerät freigeben</q-item-section>
              </q-item>
              <q-item clickable :disable="busy" @click="deviceAction(props.row, 'block_device')">
                <q-item-section>Gerät per Policy sperren</q-item-section>
              </q-item>
              <q-item clickable :disable="busy || !props.row.port_key" @click="deviceAction(props.row, 'allow_port')">
                <q-item-section>Port freigeben</q-item-section>
              </q-item>
            </q-list>
          </q-menu>
          <q-td key="name" :props="props">
            {{ props.row.name }}
            <q-badge v-if="props.row.storage" color="primary" class="q-ml-xs">Speicher</q-badge>
          </q-td>
          <q-td key="manufacturer" :props="props">{{ props.row.manufacturer }}</q-td>
          <q-td key="class" :props="props">{{ props.row.class || props.row.service }}</q-td>
          <q-td key="port" :props="props">{{ props.row.location || props.row.port_key || "-" }}</q-td>
          <q-td key="policy" :props="props">
            <q-badge :color="props.row.policy_allowed ? 'positive' : 'negative'">
              {{ props.row.policy_allowed ? "Erlaubt" : "Gesperrt" }}
            </q-badge>
          </q-td>
          <q-td key="storage" :props="props">{{ props.row.storage ? "Ja" : "Nein" }}</q-td>
          <q-td key="status" :props="props">
            <q-badge :color="props.row.enabled ? 'positive' : 'negative'">
              {{ props.row.enabled ? "Aktiv" : "Gesperrt" }}
            </q-badge>
          </q-td>
          <q-td key="actions" :props="props">
            <UiButton
              v-if="props.row.enabled"
              variant="ghost"
              size="sm"
              :disabled="busy"
              :title="offline ? 'Agent offline' : undefined"
              @click="deviceAction(props.row, 'disable')"
            >
              Jetzt sperren
            </UiButton>
            <UiButton
              v-else
              variant="ghost"
              size="sm"
              :disabled="busy"
              :title="offline ? 'Agent offline' : undefined"
              @click="deviceAction(props.row, 'enable')"
            >
              Jetzt freigeben
            </UiButton>
            <UiButton
              v-if="!props.row.policy_allowed"
              variant="ghost"
              size="sm"
              class="q-ml-xs"
              :disabled="busy"
              :title="offline ? 'Agent offline' : undefined"
              @click="deviceAction(props.row, 'allow_device')"
            >
              Gerät erlauben
            </UiButton>
            <UiButton
              v-else
              variant="ghost"
              size="sm"
              class="q-ml-xs"
              :disabled="busy"
              :title="offline ? 'Agent offline' : undefined"
              @click="deviceAction(props.row, 'block_device')"
            >
              Policy sperren
            </UiButton>
          </q-td>
        </q-tr>
      </template>
    </q-table>
  </div>
</template>

<script>
import { ref, computed, watch, onMounted } from "vue";
import { useQuasar } from "quasar";
import { RefreshCw, Search } from "lucide-vue-next";
import { getAgentUSBDevices, getAgentUSBEvents, sendAgentUSBAction } from "@/api/usb";
import { notifyError, notifySuccess } from "@/utils/notify";
import { formatDate } from "@/utils/format";
import UiButton from "@/components/ui/Button.vue";

const columns = [
  { name: "name", label: "Gerät", field: "name", align: "left", sortable: true },
  {
    name: "manufacturer",
    label: "Hersteller",
    field: "manufacturer",
    align: "left",
    sortable: true,
  },
  { name: "class", label: "Klasse", field: "class", align: "left", sortable: true },
  { name: "port", label: "Port", field: "port_key", align: "left", sortable: true },
  { name: "policy", label: "Policy", field: "policy_allowed", align: "left", sortable: true },
  { name: "storage", label: "Speicher", field: "storage", align: "left", sortable: true },
  { name: "status", label: "Status", field: "status", align: "left", sortable: true },
  { name: "actions", label: "Aktion", field: "actions", align: "left" },
];

function isProtectedDevice(device) {
  const className = String(device.class || "").toLowerCase();
  const name = `${device.name || ""} ${device.description || ""}`.toLowerCase();
  if (["keyboard", "mouse", "hidclass"].includes(className)) return true;
  return (
    name.includes("keyboard") ||
    name.includes("mouse") ||
    name.includes("hub") ||
    name.includes("host controller")
  );
}

// Mirrors validateUSBRule in api/go/internal/httpapi/agent_usb.go.
function ruleProblem(value) {
  if (!value) return "Die Regel darf nicht leer sein.";
  if (value.length > 255) return "Die Regel darf maximal 255 Zeichen lang sein.";
  if (/[,;]/.test(value))
    return "Die Regel darf kein Komma und kein Semikolon enthalten.";
  // eslint-disable-next-line no-control-regex
  if (/[\x00-\x1f\x7f]/.test(value))
    return "Die Regel darf keine Zeilenumbrüche oder Steuerzeichen enthalten.";
  return "";
}

const eventLabels = {
  connected: "Eingesteckt",
  removed: "Entfernt",
  blocked: "Blockiert",
};

const eventColors = {
  connected: "primary",
  removed: "grey-7",
  blocked: "negative",
};

export default {
  name: "USBDevices",
  components: { UiButton, RefreshCw, Search },
  props: {
    agentId: { type: String, required: true },
    agentPlatform: { type: String, required: true },
  },
  setup(props) {
    const $q = useQuasar();
    const devices = ref([]);
    const policy = ref({
      default_allowed: true,
      allowed_devices: [],
      allowed_ports: [],
      blocked_devices: [],
    });
    const filter = ref("");
    const loading = ref(false);
    const errorMessage = ref("");
    const storageOnly = ref(true);
    const hideProtected = ref(true);
    const offline = ref(false);
    const reportedAt = ref("");
    const writeProtect = ref(false);
    const writeProtectable = ref(false);
    const newRule = ref({ allowed_devices: "", allowed_ports: "", blocked_devices: "" });
    const events = ref([]);
    const eventsLoading = ref(false);
    const eventsError = ref("");

    const busy = computed(() => loading.value || offline.value);

    const ruleGroups = computed(() => [
      {
        key: "allowed_devices",
        label: "Freigegebene Geräte",
        color: "positive",
        addAction: "allow_device",
        removeAction: "remove_allowed_device",
        field: "instance_id",
        placeholder: "Instanz-ID oder VID_xxxx&PID_yyyy",
        rules: policy.value?.allowed_devices || [],
      },
      {
        key: "allowed_ports",
        label: "Freigegebene Ports",
        color: "primary",
        addAction: "allow_port",
        removeAction: "remove_allowed_port",
        field: "port_key",
        placeholder: "Port-Key",
        rules: policy.value?.allowed_ports || [],
      },
      {
        key: "blocked_devices",
        label: "Gesperrte Geräte",
        color: "negative",
        addAction: "block_device",
        removeAction: "remove_blocked_device",
        field: "instance_id",
        placeholder: "Instanz-ID oder VID_xxxx&PID_yyyy",
        rules: policy.value?.blocked_devices || [],
      },
    ]);

    const ruleCount = computed(() =>
      ruleGroups.value.reduce((sum, group) => sum + group.rules.length, 0)
    );

    const stats = computed(() => {
      const list = devices.value || [];
      return {
        total: list.length,
        storage: list.filter((d) => d.storage).length,
        blocked: list.filter((d) => !d.enabled).length,
        allowed: list.filter((d) => d.policy_allowed).length,
        policyBlocked: list.filter((d) => d.policy_blocked).length,
      };
    });

    const filteredDevices = computed(() => {
      return (devices.value || []).filter((device) => {
        if (storageOnly.value && !device.storage) return false;
        if (hideProtected.value && isProtectedDevice(device)) return false;
        return true;
      });
    });

    async function loadDevices() {
      if (!props.agentId || props.agentPlatform.toLowerCase() !== "windows") {
        return;
      }
      loading.value = true;
      errorMessage.value = "";
      try {
        const data = await getAgentUSBDevices(props.agentId);
        devices.value = Array.isArray(data?.devices) ? data.devices : [];
        offline.value = data?.offline === true;
        reportedAt.value = data?.reported_at || "";
        writeProtect.value = data?.write_protect === true;
        writeProtectable.value = data?.write_protectable === true;
        policy.value = data?.policy || {
          default_allowed: !data?.storage_blocked,
          allowed_devices: [],
          allowed_ports: [],
          blocked_devices: [],
        };
      } catch (e) {
        console.error(e);
        devices.value = [];
        offline.value = false;
        reportedAt.value = "";
        writeProtectable.value = false;
        const detail = e?.response?.data;
        errorMessage.value =
          typeof detail === "string" && detail
            ? detail
            : "USB-Liste konnte nicht geladen werden. Agent aktualisieren und Recht can_manage_usb prüfen.";
      }
      loading.value = false;
    }

    // Single gate for every write: offline agents would only fail on the wire.
    async function runAction(payload) {
      if (offline.value) {
        notifyError("Agent ist offline – die Aktion würde fehlschlagen.");
        return false;
      }
      loading.value = true;
      try {
        const result = await sendAgentUSBAction(props.agentId, payload);
        notifySuccess(result);
        await loadDevices();
        return true;
      } catch (e) {
        console.error(e);
        loading.value = false;
        return false;
      }
    }

    function deviceAction(device, action) {
      return runAction({
        action,
        instance_id: device.instance_id,
        port_key: device.port_key,
        scope: "storage",
      });
    }

    function setWriteProtect(enabled) {
      return runAction({ action: "set_write_protect", enabled });
    }

    function removeRule(group, rule) {
      return runAction({ action: group.removeAction, [group.field]: rule });
    }

    async function addRule(group) {
      const value = (newRule.value[group.key] || "").trim();
      const problem = ruleProblem(value);
      if (problem) {
        notifyError(problem);
        return;
      }
      if (await runAction({ action: group.addAction, [group.field]: value })) {
        newRule.value[group.key] = "";
      }
    }

    async function loadEvents() {
      eventsLoading.value = true;
      eventsError.value = "";
      try {
        const data = await getAgentUSBEvents(props.agentId);
        events.value = Array.isArray(data) ? data : [];
      } catch (e) {
        console.error(e);
        events.value = [];
        eventsError.value = "Ereignis-Historie konnte nicht geladen werden.";
      }
      eventsLoading.value = false;
    }

    async function bulkAction(action) {
      $q.dialog({
        title: action === "disable_all" ? "USB global ausschalten?" : "USB global erlauben?",
        message:
          action === "disable_all"
            ? "USB wird auf diesem Gerät standardmäßig gesperrt. Einzelne Geräte oder Ports können danach freigegeben werden."
            : "USB wird auf diesem Gerät wieder standardmäßig erlaubt. Einzelne gesperrte Geräte bleiben als Policy-Regel erhalten.",
        cancel: true,
        persistent: true,
      }).onOk(() => runAction({ action, scope: "storage" }));
    }

    function enforcePolicy() {
      return runAction({ action: "enforce", scope: "storage" });
    }

    watch(
      () => props.agentId,
      (value) => {
        if (value) loadDevices();
      }
    );

    onMounted(() => {
      if (props.agentId) loadDevices();
    });

    return {
      devices,
      filteredDevices,
      policy,
      filter,
      loading,
      errorMessage,
      storageOnly,
      hideProtected,
      stats,
      columns,
      loadDevices,
      deviceAction,
      bulkAction,
      enforcePolicy,
      offline,
      reportedAt,
      writeProtect,
      writeProtectable,
      setWriteProtect,
      busy,
      ruleGroups,
      ruleCount,
      newRule,
      addRule,
      removeRule,
      events,
      eventsLoading,
      eventsError,
      loadEvents,
      formatDate,
      eventLabel: (action) => eventLabels[action] || action,
      eventColor: (action) => eventColors[action] || "grey-7",
    };
  },
};
</script>
