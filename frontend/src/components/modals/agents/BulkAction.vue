<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card class="q-dialog-plugin" style="min-width: 50vw">
      <q-bar class="bg-transparent text-foreground">
        <Layers class="h-4 w-4" />
        <span class="text-base font-semibold tracking-tight">{{
          modalTitle
        }}</span>
        <q-space />
        <UiButton variant="ghost" size="icon" aria-label="Close" v-close-popup>
          <X class="h-4 w-4" />
        </UiButton>
      </q-bar>
      <q-separator />
      <q-form @submit.prevent="submit">
        <CardHeader>
          <p>Choose Target</p>
          <q-option-group
            v-model="state.target"
            :options="targetOptions"
            color="primary"
            dense
            inline
            class="q-pl-sm"
          />
        </CardHeader>

        <CardContent>
          <tactical-dropdown
            v-if="state.target === 'client'"
            :rules="[(val) => !!val || '*Required']"
            v-model="state.client"
            :options="clientOptions"
            label="Select Client"
            outlined
            mapOptions
            filterable
          />
          <tactical-dropdown
            v-else-if="state.target === 'site'"
            :rules="[(val) => !!val || '*Required']"
            v-model="state.site"
            :options="siteOptions"
            label="Select Site"
            outlined
            mapOptions
            filterable
          />
          <tactical-dropdown
            v-else-if="state.target === 'agents'"
            :rules="[(val) => !!val || '*Required']"
            v-model="state.agents"
            :options="agentOptions"
            label="Select Agents"
            filled
            multiple
            mapOptions
            filterable
          />
        </CardContent>

        <CardContent>
          <p>Agent OS</p>
          <q-option-group
            v-model="state.osType"
            :options="filteredOsTypeOptions"
            color="primary"
            dense
            inline
            class="q-pl-sm"
          />
        </CardContent>

        <CardContent v-show="state.target !== 'agents'">
          <p>Agent Type</p>
          <q-option-group
            v-model="state.monType"
            :options="monTypeOptions"
            color="primary"
            dense
            inline
            class="q-pl-sm"
          />
        </CardContent>

        <CardContent v-if="mode === 'script'" class="q-pt-none">
          <tactical-dropdown
            :rules="[(val) => !!val || '*Required']"
            v-model="state.script"
            :options="filterByPlatformOptions"
            label="Select Script"
            outlined
            mapOptions
            filterable
          >
            <template v-slot:after>
              <UiButton variant="ghost" size="sm" @click="openScriptURL"><Info class="h-4 w-4" /><q-tooltip
                  v-if="syntax"
                  class="bg-white text-primary text-body1"
                  >{{ syntax }}</q-tooltip
                ></UiButton>
            </template>
          </tactical-dropdown>
        </CardContent>
        <CardContent v-if="mode === 'script'" class="q-pt-none">
          <tactical-dropdown
            v-model="state.args"
            label="Script Arguments (press Enter after typing each argument)"
            filled
            use-input
            multiple
            hide-dropdown-icon
            input-debounce="0"
            new-value-mode="add"
          />
        </CardContent>
        <CardContent v-if="mode === 'script'" class="q-pt-none">
          <tactical-dropdown
            v-model="state.env_vars"
            :label="envVarsLabel"
            filled
            use-input
            multiple
            hide-dropdown-icon
            input-debounce="0"
            new-value-mode="add"
          />
        </CardContent>

        <CardContent v-if="mode === 'command'">
          <p>Shell</p>
          <q-option-group
            v-model="state.shell"
            :options="shellOptions"
            color="primary"
            dense
            inline
            class="q-pl-sm"
            @update:model-value="state.custom_shell = null"
          />
        </CardContent>
        <CardContent v-if="state.shell === 'custom'">
          <q-input
            v-model="state.custom_shell"
            outlined
            label="Custom shell"
            stack-label
            placeholder="/usr/bin/python3"
            :rules="[(val) => !!val || '*Required']"
          />
        </CardContent>
        <CardContent v-if="mode === 'command'">
          <q-input
            v-model="state.cmd"
            outlined
            label="Command"
            stack-label
            :placeholder="cmdPlaceholder(state.shell)"
            :rules="[(val) => !!val || '*Required']"
          />
        </CardContent>
        <CardContent v-if="supportsRunAsUser()" class="q-pt-none">
          <Tooltip :content="(runAsUserToolTip)">
            <template #trigger>
            <q-checkbox v-model="state.run_as_user" label="Run As User" />
            </template>
          </Tooltip>
        </CardContent>

        <CardContent v-if="mode === 'script'" class="q-pt-none">
          <div class="q-gutter-sm">
            <q-checkbox
              label="Save results to Custom Field"
              v-model="collector"
              @update:model-value="
                state.custom_field = null;
                state.collector_all_output = false;
              "
            />
            <q-checkbox
              v-model="state.save_to_agent_note"
              label="Save results to Agent Note"
            />
          </div>
        </CardContent>

        <CardContent v-if="mode === 'script' && collector">
          <tactical-dropdown
            :rules="[(val) => !!val || '*Required']"
            outlined
            v-model="state.custom_field"
            :options="customFieldOptions"
            label="Select custom field"
            mapOptions
            filterable
          />
          <q-checkbox
            v-model="state.collector_all_output"
            label="Save all output"
          />
        </CardContent>

        <CardContent v-if="mode === 'script' || mode === 'command'">
          <q-input
            v-model.number="state.timeout"
            dense
            outlined
            type="number"
            style="max-width: 150px"
            label="Timeout (seconds)"
            stack-label
            :rules="[
              (val) => !!val || '*Required',
              (val) => val >= 5 || 'Minimum is 5 seconds',
            ]"
          />
        </CardContent>

        <CardContent v-if="mode === 'patch'">
          <p>Action</p>
          <q-option-group
            v-model="state.patchMode"
            :options="patchModeOptions"
            color="primary"
            dense
            inline
            class="q-pl-sm"
          />
        </CardContent>

        <CardContent v-if="mode === 'usb'">
          <p>USB-Aktion</p>
          <q-option-group
            v-model="state.usbAction"
            :options="usbActionOptions"
            color="primary"
            dense
            class="q-pl-sm"
          />
        </CardContent>
        <CardContent v-if="mode === 'usb' && usbNeedsInstanceId" class="q-pt-none">
          <q-input
            v-model="state.usbInstanceId"
            outlined
            label="Geräte-/Port-ID (usbInstanceId)"
            stack-label
            placeholder="z.B. VID_0951&amp;PID_1666 oder *"
            hint="Eine Regel ohne Backslash (z.B. VID_xxxx&amp;PID_yyyy) trifft als Teilstring ein ganzes Gerätemodell. '*' gilt als Platzhalter für alle Geräte."
          />
        </CardContent>

        <CardFooter v-show="false">
          <Tooltip>
            <template #trigger>
            <q-checkbox
            v-model="state.offlineAgents"
            label="Offline Agents (Run on next checkin)" />
            </template>
          </Tooltip>
        </CardFooter>

        <CardFooter class="q-px-md q-py-md justify-end">
          <UiButton variant="ghost" type="button" v-close-popup>
            Cancel
          </UiButton>
          <UiButton variant="brand" type="submit" :disabled="loading">
            <Loader2 v-if="loading" class="h-4 w-4 animate-spin" />
            <span>Run</span>
          </UiButton>
        </CardFooter>
      </q-form>
    </Card>
  </q-dialog>
</template>

<script>
// composition imports
import {
  ref,
  reactive,
  computed,
  watch,
  onMounted,
  defineComponent,
} from "vue";
import { useDialogPluginComponent, openURL } from "quasar";
import { useScriptDropdown } from "@/composables/scripts";
import { useAgentDropdown } from "@/composables/agents";
import { useClientDropdown, useSiteDropdown } from "@/composables/clients";
import { useCustomFieldDropdown } from "@/composables/core";
import { runBulkAction } from "@/api/agents";
import { notifySuccess, notifyError } from "@/utils/notify";
import { cmdPlaceholder } from "@/composables/agents";
import { envVarsLabel, runAsUserToolTip } from "@/constants/constants";

// ui imports
import { Layers, X, Loader2 } from "lucide-vue-next";
import TacticalDropdown from "@/components/ui/TacticalDropdown.vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import UiButton from "@/components/ui/Button.vue";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";

// static data
const monTypeOptions = [
  { label: "All", value: "all" },
  { label: "Servers", value: "servers" },
  { label: "Workstations", value: "workstations" },
];

const osTypeOptions = [
  { label: "Windows", value: "windows" },
  { label: "Linux", value: "linux" },
  { label: "macOS", value: "darwin" },
  { label: "All", value: "all" },
];

const targetOptions = [
  { label: "Client", value: "client" },
  { label: "Site", value: "site" },
  { label: "Selected Agents", value: "agents" },
  { label: "All", value: "all" },
];

const patchModeOptions = [
  { label: "Scan", value: "scan" },
  { label: "Install", value: "install" },
];

const usbActionOptions = [
  { label: "USB global ausschalten", value: "disable_all" },
  { label: "USB global erlauben", value: "enable_all" },
  { label: "Policy erneut anwenden", value: "enforce" },
  { label: "Schreibschutz einschalten (nur Windows)", value: "write_protect_on" },
  { label: "Schreibschutz ausschalten (nur Windows)", value: "write_protect_off" },
  { label: "Gerätemodell freigeben", value: "allow_device" },
  { label: "Gerätemodell blockieren", value: "block_device" },
  { label: "Freigabe für Gerätemodell entfernen", value: "remove_allowed_device" },
  { label: "Blockierung für Gerätemodell entfernen", value: "remove_blocked_device" },
  { label: "Port freigeben", value: "allow_port" },
  { label: "Freigabe für Port entfernen", value: "remove_allowed_port" },
];

// Aktionen, die zusätzlich eine Geräte-/Port-Regel (usbInstanceId) brauchen.
const usbDeviceRuleActions = [
  "allow_device",
  "block_device",
  "remove_allowed_device",
  "remove_blocked_device",
  "allow_port",
  "remove_allowed_port",
];

export default defineComponent({
  name: "BulkAction",
  components: {

CardHeader, CardContent, CardFooter,
Card,TacticalDropdown, UiButton, Layers, X, Loader2 ,
    Tooltip,},
  emits: [...useDialogPluginComponent.emits],
  props: {
    mode: !String,
  },
  setup(props) {
    const shellOptions = computed(() => {
      if (state.osType === "windows") {
        return [
          { label: "CMD", value: "cmd" },
          { label: "Powershell", value: "powershell" },
        ];
      } else {
        return [
          { label: "Bash", value: "/bin/bash" },
          { label: "Custom", value: "custom" },
        ];
      }
    });

    const filteredOsTypeOptions = computed(() => {
      if (props.mode === "command")
        return osTypeOptions.filter((i) => i.value !== "all");
      else if (props.mode === "patch")
        return osTypeOptions.filter((i) => i.value === "windows");
      // Die meisten USB-Aktionen laufen auch unter Linux, nur macOS wird
      // nicht unterstützt (Schreibschutz ist ohnehin Windows-only und wird
      // serverseitig entsprechend eingeschränkt).
      else if (props.mode === "usb")
        return osTypeOptions.filter((i) => i.value !== "darwin");
      return osTypeOptions;
    });

    // quasar dialog setup
    const { dialogRef, onDialogHide } = useDialogPluginComponent();

    // dropdown setup
    const {
      script,
      plat,
      filterByPlatformOptions,
      defaultTimeout,
      defaultArgs,
      defaultEnvVars,
      syntax,
      link,
      getScriptOptions,
    } = useScriptDropdown();
    const { agents, agentOptions, getAgentOptions } = useAgentDropdown();
    const { site, siteOptions, getSiteOptions } = useSiteDropdown();
    const { client, clientOptions, getClientOptions } = useClientDropdown();
    const { customFieldOptions } = useCustomFieldDropdown({ onMount: true });

    function openScriptURL() {
      link.value ? openURL(link.value) : null;
    }

    // bulk action logic
    const state = reactive({
      mode: props.mode,
      target: "client",
      monType: "all",
      osType: "windows",
      cmd: "",
      shell: "cmd",
      custom_shell: null,
      custom_field: null,
      collector_all_output: false,
      save_to_agent_note: false,
      patchMode: "scan",
      usbAction: "disable_all",
      usbInstanceId: null,
      scope: "storage",
      offlineAgents: false,
      client,
      site,
      agents,
      script,
      timeout: defaultTimeout,
      args: defaultArgs,
      env_vars: defaultEnvVars,
      run_as_user: false,
    });
    const loading = ref(false);
    const collector = ref(false);

    const usbNeedsInstanceId = computed(() =>
      usbDeviceRuleActions.includes(state.usbAction),
    );

    watch(
      () => state.target,
      () => {
        client.value = null;
        site.value = null;
        agents.value = [];
      },
    );

    plat.value = state.osType;

    watch(
      () => state.osType,
      (newValue) => {
        state.custom_shell = null;
        state.run_as_user = false;

        if (newValue === "windows") {
          state.shell = "cmd";
        } else {
          state.shell = "/bin/bash";
        }

        // set plat to filter script options
        if (newValue === "all") plat.value = undefined;
        else plat.value = newValue;
      },
    );

    async function submit() {
      if (props.mode === "usb" && usbNeedsInstanceId.value) {
        const value = (state.usbInstanceId || "").trim();
        if (!value) {
          notifyError("Geräte-/Port-ID darf nicht leer sein.");
          return;
        }
        if (value.length > 255) {
          notifyError("Geräte-/Port-ID darf höchstens 255 Zeichen lang sein.");
          return;
        }
        if (/[,;\r\n]/.test(value)) {
          notifyError(
            "Geräte-/Port-ID darf kein Komma, Semikolon oder Zeilenumbruch enthalten.",
          );
          return;
        }
        state.usbInstanceId = value;
      }

      loading.value = true;

      try {
        const payload = { ...state };
        if (!(props.mode === "usb" && usbNeedsInstanceId.value)) {
          delete payload.usbInstanceId;
        }
        const data = await runBulkAction(payload);
        notifySuccess(data);
        onDialogHide();
      } catch (e) {}

      loading.value = false;
    }

    const supportsRunAsUser = () => {
      const modes = ["script", "command"];
      return state.osType === "windows" && modes.includes(state.mode);
    };

    // set modal title and caption
    const modalTitle = computed(() => {
      return props.mode === "command"
        ? "Run Bulk Command"
        : props.mode === "script"
          ? "Run Bulk Script"
          : props.mode === "patch"
            ? "Bulk Patch Management"
            : props.mode === "usb"
              ? "Bulk USB-Steuerung"
              : "";
    });

    // component lifecycle hooks
    onMounted(() => {
      getAgentOptions();
      getSiteOptions();
      getClientOptions();
      if (props.mode === "script") getScriptOptions();
    });

    return {
      // reactive data
      state,
      agentOptions,
      clientOptions,
      collector,
      customFieldOptions,
      siteOptions,
      filterByPlatformOptions,
      loading,
      shellOptions,
      filteredOsTypeOptions,
      usbNeedsInstanceId,

      // non-reactive data
      monTypeOptions,
      osTypeOptions,
      targetOptions,
      patchModeOptions,
      usbActionOptions,
      runAsUserToolTip,
      envVarsLabel,
      syntax,

      //computed
      modalTitle,

      //methods
      submit,
      cmdPlaceholder,
      supportsRunAsUser,
      openScriptURL,

      // quasar dialog plugin
      dialogRef,
      onDialogHide,
    };
  },
});
</script>
