                                                                                                                                                         

<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide" persistent>
    <Card class="q-dialog-plugin" style="width: 90vw; max-width: 600px">
      <div class="flex items-center gap-2 px-4 py-2 min-h-10 text-sm">
        <template v-if="!emailOnly">
          {{ schedule && !clone ? "Edit" : "Add" }} Report Schedule
        </template>
        <template v-else> Email Report </template>
        <div class="flex-1 min-w-0" />
        <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
      </div>

      <q-form @submit.prevent="submit">
        <CardHeader class="p-4">
          <q-input
            v-if="!emailOnly"
            v-model="localSchedule.name"
            label="Name"
            dense
            filled
            :rules="[(val: string) => !!val || '*Required']"
          />

          <q-toggle
            v-if="!emailOnly"
            v-model="localSchedule.enabled"
            label="Enabled"
            dense
            dense-toggle
            class="mb-2"
          />

          <tactical-dropdown
            v-model="localSchedule.report_template"
            :options="reportTemplateOptions"
            label="Report Template"
            dense
            filled
            map-options
            emit-value
            options-dense
            filterable
            :rules="[(val: number) => !!val || '*Required']"
          >
            <template #after v-if="hasDependencies">
              <q-btn
                flat
                dense
                no-caps
                :icon="!areDependenciesMet ? 'warning' : undefined"
                :color="!areDependenciesMet ? 'warning' : 'primary'"
                label="Dependencies"
                @click="openDependenciesForm"
              />
            </template>
          </tactical-dropdown>

          <q-option-group
            v-model="localSchedule.format"
            :options="formatOptions"
            label="Format"
            inline
            dense
            class="mb-2"
            :rules="[(val: number) => !!val || '*Required']"
          />

          <tactical-dropdown
            v-if="!emailOnly"
            v-model="localSchedule.schedule"
            :options="scheduleOptions"
            label="Schedule"
            map-options
            emit-value
            options-dense
            dense
            filled
            filterable
            :rules="[(val: string) => !!val || '*Required']"
          >
            <template #after>
              <UiButton variant="ghost" @click="openCoreScheduleForm"><Plus class="h-4 w-4" />Create New Schedule</UiButton>
            </template>
          </tactical-dropdown>

          <tactical-dropdown
            v-if="!emailOnly"
            v-model="localSchedule.timezone"
            :options="settings?.all_timezones || []"
            label="Timezone"
            options-dense
            dense
            filled
            filterable
            clearable
            :hint="`Default timezone ${settings?.default_time_zone} will be used if blank`"
          />

          <div class="row pt-2">
            <div class="col-9 text-weight-medium">
              Email recipients
              <Info class="h-3 w-3 cursor-pointer" />
            </div>
            <div class="col-3">
              <UiButton variant="ghost" @click="toggleAddEmail"><Plus class="h-4 w-4" />Add email</UiButton>
            </div>
            <div class="col-12">
              <q-list dense v-if="localSchedule.email_recipients.length !== 0">
                <q-item
                  v-for="email in localSchedule.email_recipients"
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
                  <q-item-label
                    >No recipients added yet. Emails will be sent to the default
                    recipients from global settings. Adding recipients here will
                    override those defaults.</q-item-label
                  >
                </q-item-section>
              </q-list>
            </div>
          </div>
          <q-checkbox
            v-if="!emailOnly"
            v-model="localSchedule.send_report_email"
            label="Send report via Email"
            class="pt-4"
            dense
          />
        </CardHeader>
        <CardFooter>
          <UiButton variant="ghost" @click="openEmailSettings"> Customize Email Content</UiButton>
        </CardFooter>
        <CardFooter class="justify-end">
          <UiButton variant="ghost" v-close-popup >Cancel</UiButton>
          <q-btn
            flat
            :label="!emailOnly ? 'Save' : 'Send'"
            color="primary"
            :loading="isLoading"
            class="ml-2"
            type="submit"
          />
        </CardFooter>
      </q-form>
    </Card>
  </q-dialog>
</template>

<script lang="ts" setup>
import { ref, watch, unref, reactive, computed, onMounted } from "vue";
import { useQuasar, useDialogPluginComponent, extend } from "quasar";
import { until } from "@vueuse/shared";
import {
  useSharedReportSchedules,
  useSharedReportTemplates,
} from "../api/reporting";
import { useReportTemplateDropdown } from "../composables";
import { useScheduleDropdown } from "@/core/settings/composables";
import { isValidEmail } from "@/utils/validation";
import { notifyWarning } from "@/utils/notify";

// ui imports
import ReportDependencyPrompt from "./ReportDependencyPrompt.vue";
import ScheduleForm from "@/core/settings/components/ScheduleForm.vue";
import TacticalDropdown from "@/components/ui/TacticalDropdown.vue";

import type {
  ReportSchedule,
  ReportFormat,
  ReportTemplate,
  ReportDependencies,
  EmailSettings,
} from "../types/reporting";
import ReportEmailSettingsForm from "./ReportEmailSettingsForm.vue";
import { fetchCoreSettings } from "@/api/core";
import { CoreSetting } from "@/types/core/settings";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import Card from "@/components/ui/Card.vue";
import { Info, Trash2 } from "lucide-vue-next"
import UiButton from "@/components/ui/Button.vue";;

const props = defineProps<{
  schedule?: ReportSchedule;
  reportTemplate?: number;
  clone?: boolean;
  emailOnly?: boolean;
}>();

const { dialogRef, onDialogHide, onDialogOK } = useDialogPluginComponent();
defineEmits(useDialogPluginComponent.emits);

const { addReportSchedule, editReportSchedule, isLoading, isError } =
  useSharedReportSchedules;

const { reportTemplates, emailReport } = useSharedReportTemplates;

const $q = useQuasar();

const { reportTemplateOptions } = useReportTemplateDropdown();
const { scheduleOptions } = useScheduleDropdown();

const formatOptions: { label: string; value: ReportFormat }[] = [
  { label: "HTML", value: "html" },
  { label: "PDF", value: "pdf" },
  { label: "Plain Text (or CSV)", value: "plaintext" },
];

const localSchedule = reactive<ReportSchedule>(
  props.schedule
    ? extend(true, {}, props.schedule)
    : {
        id: 0,
        name: "",
        enabled: true,
        report_template: props.reportTemplate,
        format: "html",
        schedule: undefined,
        email_recipients: [],
        send_report_email: true,
        dependencies: {},
        email_settings: {
          subject: "",
          body: "",
          attachment_name: "",
          attachment_extension: "",
          include_report_link: false,
        },
        timezone: null,
      },
);

const selectedTemplate = ref<ReportTemplate | null>(null);

const areDependenciesMet = computed(() => {
  const required = selectedTemplate.value?.depends_on;

  if (!required || required.length === 0) {
    return true;
  }

  return required.every((key) => localSchedule.dependencies[key] != null);
});

// set selected template if editing the form or r
if (
  props.reportTemplate ||
  (props.schedule && props.schedule.report_template)
) {
  const template = reportTemplates.value.find(
    (t) => t.id === localSchedule?.report_template,
  );
  if (template?.depends_on && template.depends_on.length > 0) {
    selectedTemplate.value = template;
  }
}

const hasDependencies = computed(() => {
  if (selectedTemplate.value && selectedTemplate.value.depends_on) {
    return selectedTemplate.value.depends_on.length > 0;
  }
  return false;
});

watch(
  () => localSchedule.report_template,
  (newValue) => {
    localSchedule.dependencies = {};
    selectedTemplate.value = null;

    if (newValue) {
      const template = reportTemplates.value.find((t) => t.id === newValue);
      if (template?.depends_on && template.depends_on.length > 0) {
        selectedTemplate.value = template;
      }
    }
  },
);

function openDependenciesForm() {
  $q.dialog({
    component: ReportDependencyPrompt,
    componentProps: {
      dependsOn: selectedTemplate.value?.depends_on,
      values: localSchedule.dependencies,
    },
  }).onOk((data: ReportDependencies) => {
    localSchedule.dependencies = unref(data);
  });
}

function openCoreScheduleForm() {
  $q.dialog({
    component: ScheduleForm,
  });
}

function openEmailSettings() {
  $q.dialog({
    component: ReportEmailSettingsForm,
    componentProps: {
      emailSettings: localSchedule.email_settings,
      format: localSchedule.format,
    },
  }).onOk((data: EmailSettings) => (localSchedule.email_settings = data));
}

function toggleAddEmail() {
  $q.dialog({
    title: "Add email",
    prompt: {
      model: "",
      isValid: (val) => isValidEmail(val),
      type: "email",
    },
    color: "primary",
    cancel: true,
    ok: { label: "Add", color: "primary" },
    persistent: false,
  }).onOk((data) => {
    localSchedule.email_recipients.push(data);
  });
}

function removeEmail(email: string) {
  const removed = localSchedule.email_recipients.filter((k) => k !== email);
  localSchedule.email_recipients = removed;
}

async function submit() {
  // make sure dependencies are set
  if (!areDependenciesMet.value) {
    notifyWarning(
      `All required dependencies must be set before ${!props.emailOnly ? "saving" : "sending"}.`,
    );
    return;
  }

  if (props.emailOnly && props.reportTemplate) {
    if (props.reportTemplate)
      emailReport(props.reportTemplate, {
        format: localSchedule.format,
        email_recipients: localSchedule.email_recipients,
        dependencies: localSchedule.dependencies,
        email_settings: localSchedule.email_settings,
      });
  } else if (!props.clone && props.schedule) {
    editReportSchedule(props.schedule.id, localSchedule);
  } else {
    addReportSchedule(localSchedule);
  }
  await until(isLoading).not.toBeTruthy();
  if (isError.value) return;

  onDialogOK();
}

const settings = ref<CoreSetting | null>(null);

async function getCoreSettings() {
  settings.value = await fetchCoreSettings();
}

onMounted(getCoreSettings);
</script>
