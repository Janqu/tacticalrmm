<template>
    <Card style="width: 90vw; max-width: 90vw">
      <q-bar class="bg-transparent text-foreground">
        <BellRing class="h-4 w-4" />
        <span class="text-base font-semibold tracking-tight">
          {{ alertTemplate ? "Edit Alert Template" : "Add Alert Template" }}
        </span>
        <q-space />
        <UiButton variant="ghost" size="icon" aria-label="Close" @click="onDialogHide">
          <X class="h-4 w-4" />
        </UiButton>
      </q-bar>
        <q-separator />
        <q-stepper
          v-model="step"
          ref="stepper"
          alternative-labels
          header-nav
          color="primary"
          animated
        >
          <q-step
            :name="1"
            :error="!template.name && step > 1"
            title="General Settings"
            icon="settings"
          >
            <Card>
              <CardHeader>
                <label class="space-y-1 text-sm">
                  <span>Name</span>
                  <Input v-model="template.name" required />
                </label>
              </CardHeader>

              <CardContent>
                <Switch v-model="template.is_active" label="Enabled" />
              </CardContent>

              <div class="q-pl-md text-subtitle1">
                Email Settings (Overrides global email settings)
              </div>

              <CardContent>
                <label class="q-mb-sm space-y-1 text-sm">
                  <span>Email From address</span>
                  <Input v-model="template.email_from" />
                </label>
              </CardContent>

              <CardContent class="row">
                <div class="col-2 q-mb-sm">Email recipients</div>
                <div class="col-4 q-mb-sm">
                  <q-list dense v-if="template.email_recipients.length !== 0">
                    <q-item
                      v-for="email in template.email_recipients"
                      :key="email"
                      dense
                    >
                      <q-item-section>
                        <q-item-label>{{ email }}</q-item-label>
                      </q-item-section>
                      <q-item-section side>
                        <Trash2 class="cursor-pointer" @click="removeEmail(email)" />
                      </q-item-section>
                    </q-item>
                  </q-list>
                  <q-list v-else>
                    <q-item-section>
                      <q-item-label>No recipients</q-item-label>
                    </q-item-section>
                  </q-list>
                </div>
                <div class="col-3 q-mb-sm"></div>
                <div class="col-3 q-mb-sm">
                  <UiButton variant="secondary" size="sm" @click="toggleAddEmail"><Plus class="h-4 w-4" />Add email</UiButton>
                </div>
              </CardContent>

              <div class="q-pl-md text-subtitle1">
                SMS Settings (Overrides global SMS settings)
              </div>

              <CardFooter class="row">
                <div class="col-2 q-mb-sm">SMS recipients</div>
                <div class="col-4 q-mb-md">
                  <q-list dense v-if="template.text_recipients.length !== 0">
                    <q-item
                      v-for="num in template.text_recipients"
                      :key="num"
                      dense
                    >
                      <q-item-section>
                        <q-item-label>{{ num }}</q-item-label>
                      </q-item-section>
                      <q-item-section side>
                        <Trash2 class="cursor-pointer" @click="removeSMSNumber(num)" />
                      </q-item-section>
                    </q-item>
                  </q-list>
                  <q-list v-else>
                    <q-item-section>
                      <q-item-label>No recipients</q-item-label>
                    </q-item-section>
                  </q-list>
                </div>
                <div class="col-3 q-mb-sm"></div>
                <div class="col-3 q-mb-sm">
                  <UiButton variant="secondary" size="sm" class="cursor-pointer" @click="toggleAddSMSNumber"><Plus class="h-4 w-4" />Add sms number</UiButton>
                </div>
              </CardFooter>
            </Card>
          </q-step>

          <q-step :name="2" title="Alert Actions" icon="warning">
            <Card>
              <div class="q-pl-md text-subtitle1">
                <Tooltip :content="&quot;The selected action will run when an alert is triggered.&quot;">
                  <template #trigger>
                  <span style="text-decoration: underline; cursor: help"
                    >Alert Failure Settings
                  </span>
                  </template>
                </Tooltip>
              </div>

              <CardHeader>
                <RadioGroup
                  v-model="template.action_type"
                  class="q-pb-sm"
                  :options="actionTypeRadioOptions"
                  orientation="horizontal"
                />

                <tactical-dropdown
                  v-if="template.action_type == 'script'"
                  class="q-mb-sm"
                  label="Failure script"
                  outlined
                  clearable
                  v-model="template.action"
                  :options="scriptOptions"
                  mapOptions
                  filterable
                  :rules="[(val) => !!val || '*Required']"
                />

                <tactical-dropdown
                  v-else-if="template.action_type == 'server'"
                  class="q-mb-sm"
                  label="Failure script"
                  outlined
                  clearable
                  v-model="template.action"
                  :options="serverScriptOptions"
                  mapOptions
                  filterable
                />

                <tactical-dropdown
                  v-else
                  class="q-mb-sm"
                  label="Failure Web Hook"
                  outlined
                  clearable
                  v-model="template.action_rest"
                  :options="restActionOptions"
                  mapOptions
                  filterable
                />

                <q-select
                  v-if="template.action_type !== 'rest'"
                  class="q-mb-sm"
                  dense
                  label="Failure script arguments (press Enter after typing each argument)"
                  filled
                  v-model="template.action_args"
                  use-input
                  use-chips
                  multiple
                  hide-dropdown-icon
                  input-debounce="0"
                  new-value-mode="add"
                />

                <q-select
                  v-if="template.action_type !== 'rest'"
                  class="q-mb-sm"
                  dense
                  label="Failure script environment vars (press Enter after typing each key=value pair)"
                  filled
                  v-model="template.action_env_vars"
                  use-input
                  use-chips
                  multiple
                  hide-dropdown-icon
                  input-debounce="0"
                  new-value-mode="add"
                />

                <label
                  v-if="template.action_type !== 'rest'"
                  class="q-mb-sm space-y-1 text-sm"
                >
                  <span>Failure script timeout (seconds)</span>
                  <Input
                    v-model.number="template.action_timeout"
                    type="number"
                    required
                  />
                </label>
              </CardHeader>

              <div class="q-pl-md text-subtitle1">
                <Tooltip :content="&quot;The selected action will run when an alert is resolved.&quot;">
                  <template #trigger>
                  <span style="text-decoration: underline; cursor: help"
                    >Alert Resolved Settings
                  </span>
                  </template>
                </Tooltip>
              </div>

              <CardContent>
                <RadioGroup
                  v-model="template.resolved_action_type"
                  class="q-pb-sm"
                  :options="actionTypeRadioOptions"
                  orientation="horizontal"
                />

                <tactical-dropdown
                  v-if="template.resolved_action_type === 'script'"
                  class="q-mb-sm"
                  label="Resolved Script"
                  outlined
                  clearable
                  v-model="template.resolved_action"
                  :options="scriptOptions"
                  mapOptions
                  filterable
                />

                <tactical-dropdown
                  v-else-if="template.resolved_action_type === 'server'"
                  class="q-mb-sm"
                  label="Resolved Script"
                  outlined
                  clearable
                  v-model="template.resolved_action"
                  :options="serverScriptOptions"
                  mapOptions
                  filterable
                />

                <tactical-dropdown
                  v-else
                  class="q-mb-sm"
                  label="Resolved Web Hook"
                  outlined
                  clearable
                  v-model="template.resolved_action_rest"
                  :options="restActionOptions"
                  mapOptions
                  filterable
                />

                <q-select
                  v-if="template.resolved_action_type !== 'rest'"
                  class="q-mb-sm"
                  dense
                  label="Resolved script arguments (press Enter after typing each argument)"
                  filled
                  v-model="template.resolved_action_args"
                  use-input
                  use-chips
                  multiple
                  hide-dropdown-icon
                  input-debounce="0"
                  new-value-mode="add"
                />

                <q-select
                  v-if="template.resolved_action_type !== 'rest'"
                  class="q-mb-sm"
                  dense
                  label="Resolved action environment vars (press Enter after typing each key=value pair)"
                  filled
                  v-model="template.resolved_action_env_vars"
                  use-input
                  use-chips
                  multiple
                  hide-dropdown-icon
                  input-debounce="0"
                  new-value-mode="add"
                />

                <label
                  v-if="template.resolved_action_type !== 'rest'"
                  class="q-mb-sm space-y-1 text-sm"
                >
                  <span>Resolved script timeout (seconds)</span>
                  <Input
                    v-model.number="template.resolved_action_timeout"
                    type="number"
                    required
                  />
                </label>
              </CardContent>

              <div class="q-pl-md text-subtitle1">
                <Tooltip>
                  <template #trigger>
                  <span style="text-decoration: underline; cursor: help"
                    >Run actions only on
                  </span>
                  </template>
                    The selected action will only run on the following types of
                                      alerts
                </Tooltip>
              </div>

              <CardFooter>
                <Switch v-model="template.agent_script_actions" label="Agents" />

                <Switch v-model="template.check_script_actions" label="Checks" />

                <Switch v-model="template.task_script_actions" label="Tasks" />
              </CardFooter>
            </Card>
          </q-step>

          <q-step :name="3" title="Agent Overdue Settings" icon="devices">
            <Card>
              <div class="q-pl-md text-subtitle1">
                <Tooltip>
                  <template #trigger>
                  <span style="text-decoration: underline; cursor: help"
                    >Alert Failure Settings
                  </span>
                  </template>
                    Select what notifications should be sent when an agent is
                                      overdue. Enabled will override the agent notification settings
                                      and always notify. Not configured will use what notification
                                      settings are configured on the agent. Disabled will override
                                      the agent notification settings and never notify.
                </Tooltip>
              </div>
              <CardHeader>
                <q-toggle
                  v-model="template.agent_always_email"
                  label="Email"
                  color="green"
                  left-label
                  toggle-indeterminate
                />
                <q-toggle
                  v-model="template.agent_always_text"
                  label="Text"
                  color="green"
                  left-label
                  toggle-indeterminate
                />
                <q-toggle
                  v-model="template.agent_always_alert"
                  label="Dashboard"
                  color="green"
                  left-label
                  toggle-indeterminate
                />
              </CardHeader>
              <CardContent>
                <label class="space-y-1 text-sm">
                  <span>Alert again if not resolved after (days)</span>
                  <Input
                    v-model.number="template.agent_periodic_alert_days"
                    type="number"
                    min="0"
                  />
                </label>
              </CardContent>

              <div class="q-pl-md text-subtitle1">
                <Tooltip>
                  <template #trigger>
                  <span style="text-decoration: underline; cursor: help"
                    >Alert Resolved Settings
                  </span>
                  </template>
                    Select what notifications should be sent when an overdue agent
                                      is back online.
                </Tooltip>
              </div>
              <CardFooter>
                <Switch v-model="template.agent_email_on_resolved" label="Email" />
                <Switch v-model="template.agent_text_on_resolved" label="Text" />
              </CardFooter>
            </Card>
          </q-step>

          <q-step :name="4" title="Check Settings" icon="fas fa-check-double">
            <Card>
              <div class="q-pl-md text-subtitle1">
                <Tooltip>
                  <template #trigger>
                  <span style="text-decoration: underline; cursor: help"
                    >Alert Failure Settings
                  </span>
                  </template>
                    Select what notifications are sent when a check fails. Enabled
                                      will override the check notification settings and always
                                      notify. Not configured will use the notification settings
                                      configured on the check. Disabled will override the check
                                      notification settings and never notify.
                </Tooltip>
              </div>

              <CardHeader>
                <q-toggle
                  v-model="template.check_always_email"
                  label="Email"
                  color="green"
                  left-label
                  toggle-indeterminate
                />
                <q-toggle
                  v-model="template.check_always_text"
                  label="Text"
                  color="green"
                  left-label
                  toggle-indeterminate
                />
                <q-toggle
                  v-model="template.check_always_alert"
                  label="Dashboard"
                  color="green"
                  left-label
                  toggle-indeterminate
                />
              </CardHeader>

              <CardContent>
                <q-select
                  label="Only email on alert severity"
                  hint="Defaults to 'error' and 'warning'"
                  v-model="template.check_email_alert_severity"
                  outlined
                  dense
                  options-dense
                  multiple
                  use-chips
                  emit-value
                  map-options
                  :options="severityOptions"
                />
              </CardContent>

              <CardContent>
                <q-select
                  label="Only text on alert severity"
                  hint="Defaults to 'error' and 'warning'"
                  v-model="template.check_text_alert_severity"
                  outlined
                  dense
                  options-dense
                  multiple
                  use-chips
                  emit-value
                  map-options
                  :options="severityOptions"
                />
              </CardContent>

              <CardContent>
                <q-select
                  label="Only show dashboard alert on severity"
                  hint="Defaults to 'error', 'warning', and 'info'"
                  v-model="template.check_dashboard_alert_severity"
                  outlined
                  dense
                  options-dense
                  multiple
                  use-chips
                  emit-value
                  map-options
                  :options="severityOptions"
                />
              </CardContent>

              <CardContent>
                <label class="space-y-1 text-sm">
                  <span>Alert again if not resolved after (days)</span>
                  <Input
                    v-model.number="template.check_periodic_alert_days"
                    type="number"
                    min="0"
                  />
                </label>
              </CardContent>

              <div class="q-pl-md text-subtitle1">
                <Tooltip>
                  <template #trigger>
                  <span style="text-decoration: underline; cursor: help"
                    >Alert Resolved Settings
                  </span>
                  </template>
                    Select what notifications are sent when a failed check is
                                      resolved.
                </Tooltip>
              </div>
              <CardFooter>
                <Switch v-model="template.check_email_on_resolved" label="Email" />
                <Switch v-model="template.check_text_on_resolved" label="Text" />
              </CardFooter>
            </Card>
          </q-step>

          <q-step :name="5" title="Automated Task Settings" icon="fas fa-tasks">
            <Card>
              <div class="q-pl-md text-subtitle1">
                <Tooltip>
                  <template #trigger>
                  <span style="text-decoration: underline; cursor: help"
                    >Alert Failure Settings
                  </span>
                  </template>
                    Select what notifications are sent when an automated task
                                      fails. Enabled will override the task notification settings
                                      and always notify. Not configured will use the notification
                                      settings configured on the task. Disabled will override the
                                      task notification settings and never notify.
                </Tooltip>
              </div>

              <CardHeader>
                <q-toggle
                  v-model="template.task_always_email"
                  label="Email"
                  color="green"
                  left-label
                  toggle-indeterminate
                />
                <q-toggle
                  v-model="template.task_always_text"
                  label="Text"
                  color="green"
                  left-label
                  toggle-indeterminate
                />
                <q-toggle
                  v-model="template.task_always_alert"
                  label="Dashboard"
                  color="green"
                  left-label
                  toggle-indeterminate
                />
              </CardHeader>

              <CardContent>
                <q-select
                  label="Only email on alert severity"
                  hint="Defaults to 'error' and 'warning'"
                  v-model="template.task_email_alert_severity"
                  outlined
                  dense
                  options-dense
                  multiple
                  use-chips
                  emit-value
                  map-options
                  :options="severityOptions"
                />
              </CardContent>

              <CardContent>
                <q-select
                  label="Only text on alert severity"
                  hint="Defaults to 'error' and 'warning'"
                  v-model="template.task_text_alert_severity"
                  outlined
                  dense
                  options-dense
                  multiple
                  use-chips
                  emit-value
                  map-options
                  :options="severityOptions"
                />
              </CardContent>

              <CardContent>
                <q-select
                  label="Only show dashboard alert on severity"
                  hint="Defaults to 'error', 'warning', and 'info'"
                  v-model="template.task_dashboard_alert_severity"
                  outlined
                  dense
                  options-dense
                  multiple
                  use-chips
                  emit-value
                  map-options
                  :options="severityOptions"
                />
              </CardContent>

              <CardContent>
                <label class="space-y-1 text-sm">
                  <span>Alert again if not resolved (days)</span>
                  <Input
                    v-model.number="template.task_periodic_alert_days"
                    type="number"
                    min="0"
                  />
                </label>
              </CardContent>

              <div class="q-pl-md text-subtitle1">
                <Tooltip>
                  <template #trigger>
                  <span style="text-decoration: underline; cursor: help"
                    >Alert Resolved Settings
                  </span>
                  </template>
                    Select what notifications are sent when a failed task is
                                      resolved.
                </Tooltip>
              </div>
              <CardFooter>
                <Switch v-model="template.task_email_on_resolved" label="Email" />
                <Switch v-model="template.task_text_on_resolved" label="Text" />
              </CardFooter>
            </Card>
          </q-step>
          <template v-slot:navigation>
            <q-stepper-navigation class="row">
              <UiButton
                v-if="step > 1"
                variant="outline"
                type="button"
                class="q-mr-xs"
                @click="stepper?.previous()"
              >
                Back
              </UiButton>
              <UiButton
                v-if="step < 5"
                variant="brand"
                type="button"
                @click="stepper?.next()"
              >
                Next
              </UiButton>
              <q-space />
              <UiButton variant="brand" type="button" :disabled="loading" @click="onSubmit">
                <Loader2 v-if="loading" class="h-4 w-4 animate-spin" />
                <span>Submit</span>
              </UiButton>
            </q-stepper-navigation>
          </template>
        </q-stepper>
      </Card>
</template>

<script setup lang="ts">
import { computed, ref, reactive, watch, nextTick } from "vue";
import { useQuasar, type QStepper } from "quasar";
import { useDialogComponent } from "@/composables/dialog";
import { BellRing, X, Loader2, Trash2 } from "lucide-vue-next";;
import { useScriptDropdown } from "@/composables/scripts";
import { useURLActionDropdown } from "@/composables/core";
import { notifyError, notifySuccess } from "@/utils/notify";
import { addAlertTemplate, saveAlertTemplate } from "@/api/alerts";
import { isValidEmail } from "@/utils/validation";

// components
import UiButton from "@/components/ui/Button.vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import TacticalDropdown from "@/components/ui/TacticalDropdown.vue";
import Input from "@/components/ui/Input.vue";
import RadioGroup from "@/components/ui/RadioGroup.vue";
import Switch from "@/components/ui/Switch.vue";

// types
import type { AlertTemplate, AlertSeverity } from "@/types/alerts";
import { useConfigStore } from "@/stores";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";

// store
const hosted = computed(() => useConfigStore().hosted);
const server_scripts_enabled = computed(
  () => useConfigStore().serverScriptsEnabled,
);

// props
const props = defineProps<{
  alertTemplate?: AlertTemplate;
}>();

// emits
defineEmits(["ok", "hide"]);

// setup quasar plugins
const { onDialogHide, onDialogOK } = useDialogComponent();
const $q = useQuasar();

const step = ref(1);

// setup script dropdowns
const {
  script: failureAction,
  defaultArgs: failureArgs,
  defaultEnvVars: failureEnvVars,
  defaultTimeout: failureTimeout,
  serverScriptOptions,
  scriptOptions,
} = useScriptDropdown({ script: props.alertTemplate?.action, onMount: true });

const {
  script: resolvedAction,
  defaultArgs: resolvedArgs,
  defaultEnvVars: resolvedEnvVars,
  defaultTimeout: resolvedTimeout,
} = useScriptDropdown({
  script: props.alertTemplate?.resolved_action,
  onMount: true,
});

// setup custom field dropdown
const { restActionOptions } = useURLActionDropdown({ onMount: true });

// alert template form logic
const template: AlertTemplate = props.alertTemplate
  ? reactive(Object.assign({}, { ...props.alertTemplate }))
  : reactive({
      id: 0,
      name: "",
      is_active: true,
      action_type: "script",
      action: failureAction,
      action_rest: undefined,
      action_args: failureArgs,
      action_env_vars: failureEnvVars,
      action_timeout: failureTimeout,
      resolved_action_type: "script",
      resolved_action: resolvedAction,
      resolved_action_rest: undefined,
      resolved_action_args: resolvedArgs,
      resolved_action_env_vars: resolvedEnvVars,
      resolved_action_timeout: resolvedTimeout,
      email_recipients: [] as string[],
      email_from: "",
      text_recipients: [] as string[],
      agent_email_on_resolved: false,
      agent_text_on_resolved: false,
      agent_always_email: null,
      agent_always_text: null,
      agent_always_alert: null,
      agent_periodic_alert_days: 0,
      agent_script_actions: true,
      check_email_alert_severity: [] as AlertSeverity[],
      check_text_alert_severity: [] as AlertSeverity[],
      check_dashboard_alert_severity: [] as AlertSeverity[],
      check_email_on_resolved: false,
      check_text_on_resolved: false,
      check_always_email: null,
      check_always_text: null,
      check_always_alert: null,
      check_periodic_alert_days: 0,
      check_script_actions: true,
      task_email_alert_severity: [] as AlertSeverity[],
      task_text_alert_severity: [] as AlertSeverity[],
      task_dashboard_alert_severity: [] as AlertSeverity[],
      task_email_on_resolved: false,
      task_text_on_resolved: false,
      task_always_email: null,
      task_always_text: null,
      task_always_alert: null,
      task_periodic_alert_days: 0,
      task_script_actions: true,
    });

// reset selected script if action type is changed
watch(
  () => template.action_type,
  () => {
    template.action_rest = undefined;
    template.action = undefined;
    template.action_args = [];
    template.action_env_vars = [];
    template.action_timeout = 30;
  },
);

watch(
  () => template.resolved_action_type,
  () => {
    template.resolved_action_rest = undefined;
    template.resolved_action = undefined;
    template.resolved_action_args = [];
    template.resolved_action_env_vars = [];
    template.resolved_action_timeout = 30;
  },
);

// sync selected script to scriptdropdown
// only add watchers if editting template
if (props.alertTemplate) {
  watch(
    () => template.action,
    (newValue) => {
      if (newValue) {
        failureAction.value = newValue;

        // wait for the script change to happen
        nextTick(() => {
          template.action_args = failureArgs.value;
          template.action_env_vars = failureEnvVars.value;
          template.action_timeout = failureTimeout.value;
        });
      }
    },
  );

  watch(
    () => template.resolved_action,
    (newValue) => {
      if (newValue) {
        resolvedAction.value = newValue;

        // wait for the script change to happen
        nextTick(() => {
          template.resolved_action_args = resolvedArgs.value;
          template.resolved_action_env_vars = resolvedEnvVars.value;
          template.resolved_action_timeout = resolvedTimeout.value;
        });
      }
    },
  );
}

const severityOptions = [
  { label: "Error", value: "error" },
  { label: "Warning", value: "warning" },
  { label: "Informational", value: "info" },
];

const staticActionTypeOptions = [
  { label: "Send a Web Hook", value: "rest" },
  { label: "Run script on Agent", value: "script" },
  { label: "Run script on TRMM Server", value: "server" },
];

const actionTypeOptions = computed(() => {
  // don't show for hosted at all
  if (hosted.value) {
    return staticActionTypeOptions.filter(
      (option) => option.value !== "server",
    );
  }
  // disable the server script radio button if feature is disabled globally
  const modifiedOptions = staticActionTypeOptions.map((option) => {
    if (!server_scripts_enabled.value && option.value === "server") {
      return { ...option, disable: true };
    }
    return option;
  });

  return modifiedOptions;
});

// RadioGroup reads a disabled flag, Quasar used "disable"
const actionTypeRadioOptions = computed(() =>
  (
    actionTypeOptions.value as {
      label: string;
      value: string;
      disable?: boolean;
    }[]
  ).map((option) => ({
    label: option.label,
    value: option.value,
    disabled: option.disable === true,
  })),
);

const stepper = ref<QStepper | null>(null);
function toggleAddEmail() {
  $q.dialog({
    title: "Add email",
    prompt: {
      model: "",
      isValid: (val) => isValidEmail(val),
      type: "email",
    },
    cancel: true,
    ok: { label: "Add", color: "primary" },
    persistent: false,
  }).onOk((data) => {
    template.email_recipients.push(data);
  });
}

function toggleAddSMSNumber() {
  $q.dialog({
    title: "Add number",
    message:
      "Use E.164 format: must have the <b>+</b> symbol and <span class='text-red'>country code</span>, followed by the <span class='text-green'>phone number</span> e.g. <b>+<span class='text-red'>1</span><span class='text-green'>2131231234</span></b>",
    prompt: {
      model: "",
    },
    html: true,
    cancel: true,
    ok: { label: "Add", color: "primary" },
    persistent: false,
  }).onOk((data: string) => {
    template.text_recipients.push(data);
  });
}

function removeEmail(email: string) {
  const removed = template.email_recipients.filter((k) => k !== email);
  template.email_recipients = removed;
}

function removeSMSNumber(num: string) {
  const removed = template.text_recipients.filter((k) => k !== num);
  template.text_recipients = removed;
}

const loading = ref(false);

async function onSubmit() {
  // TODO rework this ghetto form validation
  if (!template.name) {
    notifyError("Name needs to be set");
    return;
  }

  loading.value = true;

  if (props.alertTemplate) {
    try {
      await saveAlertTemplate(template.id, template);
      notifySuccess("Alert Template edited!");
      onDialogOK();
    } catch {
    } finally {
      loading.value = false;
    }
  } else {
    try {
      await addAlertTemplate(template);
      notifySuccess("Alert Template edited!");
      onDialogOK();
    } catch {
    } finally {
      loading.value = false;
    }
  }
}
</script>
