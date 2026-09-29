<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card class="q-dialog-plugin" style="width: 60vw">
      <q-bar>
        {{ check ? "Edit Event Log Check" : "Add Event Log Check" }}
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>

      <q-form @submit.prevent="beforeSubmit">
        <div style="max-height: 70vh" class="scroll">
          <CardHeader>
            <q-input
              dense
              outlined
              v-model="state.name"
              label="Descriptive Name"
              :rules="[(val) => !!val || '*Required']"
            />
          </CardHeader>
          <CardContent>
            <q-select
              dense
              options-dense
              outlined
              v-model="state.log_name"
              :options="logNameOptions"
              label="Event log to query"
            />
          </CardContent>
          <CardContent>
            <q-select
              dense
              options-dense
              outlined
              v-model="state.fail_when"
              :options="failWhenOptions"
              label="Fail When"
              emit-value
              map-options
            />
          </CardContent>
          <CardContent>
            <q-input
              dense
              outlined
              v-model="state.event_id"
              label="Event ID (Use * to match every event ID)"
              :rules="[(val) => validateEventID(val) || 'Invalid Event ID']"
            />
          </CardContent>
          <CardContent>
            <q-checkbox v-model="eventSource" label="Event source" />
            <q-input
              dense
              outlined
              v-model="state.event_source"
              :disable="!eventSource"
            />
          </CardContent>
          <CardContent>
            <q-checkbox
              v-model="eventMessage"
              label="Message contains string"
            />
            <q-input
              dense
              outlined
              v-model="state.event_message"
              :disable="!eventMessage"
            />
          </CardContent>
          <CardContent>
            <q-input
              dense
              outlined
              v-model.number="state.search_last_days"
              label="How many previous days to search (Enter 0 for the entire log)"
              :rules="[
                (val) => !!val.toString() || '*Required',
                (val) => val >= 0 || 'Min 0',
                (val) => val <= 9999 || 'Max 9999',
              ]"
            />
          </CardContent>
          <CardContent>
            <span>Event Type:</span>
            <div class="q-gutter-sm">
              <q-radio
                dense
                v-model="state.event_type"
                val="INFO"
                label="Information"
              />
              <q-radio
                dense
                v-model="state.event_type"
                val="WARNING"
                label="Warning"
              />
              <q-radio
                dense
                v-model="state.event_type"
                val="ERROR"
                label="Error"
              />
              <q-radio
                dense
                v-model="state.event_type"
                val="AUDIT_SUCCESS"
                label="Success Audit"
              />
              <q-radio
                dense
                v-model="state.event_type"
                val="AUDIT_FAILURE"
                label="Failure Audit"
              />
            </div>
          </CardContent>
          <CardContent>
            <q-select
              outlined
              dense
              options-dense
              map-options
              emit-value
              v-model="state.alert_severity"
              :options="severityOptions"
              label="Alert Severity"
            />
          </CardContent>
          <CardContent>
            <q-input
              label="Number of events found before alert"
              dense
              outlined
              type="number"
              v-model.number="state.number_of_events_b4_alert"
            />
          </CardContent>
          <CardContent>
            <q-select
              outlined
              dense
              options-dense
              v-model="state.fails_b4_alert"
              :options="failOptions"
              label="Number of consecutive failures before alert"
            />
          </CardContent>
          <CardFooter>
            <q-input
              outlined
              dense
              type="number"
              v-model.number="state.run_interval"
              label="Run this check every (seconds)"
              hint="Setting this value to anything other than 0 will override the 'Run checks every' setting on the agent"
            />
          </CardFooter>
        </div>
        <CardFooter class="justify-end">
          <UiButton variant="ghost" v-close-popup>Cancel</UiButton>
          <UiButton variant="ghost" :loading="loading" type="submit">Save</UiButton>
        </CardFooter>
      </q-form>
    </Card>
  </q-dialog>
</template>

<script>
// composition imports
import { ref, watch } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useDialogPluginComponent } from "quasar";
import { useCheckModal } from "@/composables/checks";
import { validateEventID } from "@/utils/validation";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";

export default {
  components: {


 UiButton,

 CardHeader, CardContent, CardFooter,
 Card, Tooltip },
  name: "EventLogCheck",
  emits: [...useDialogPluginComponent.emits],
  props: {
    check: Object,
    parent: Object, // {agent: agent.agent_id} or {policy: policy.id}
  },
  setup(props) {
    // setup quasar dialog
    const { dialogRef, onDialogHide, onDialogOK } = useDialogPluginComponent();

    // check logic
    const {
      state,
      loading,
      submit,
      failOptions,
      logNameOptions,
      failWhenOptions,
      severityOptions,
    } = useCheckModal({
      editCheck: props.check,
      initialState: {
        ...props.parent,
        check_type: "eventlog",
        log_name: "Application",
        event_id: null,
        event_source: null,
        event_message: null,
        event_type: "INFO",
        fail_when: "contains",
        search_last_days: 1,
        fails_b4_alert: 1,
        number_of_events_b4_alert: 1,
        event_id_is_wildcard: false,
        alert_severity: "warning",
        run_interval: 0,
      },
    });

    const eventMessage = ref(false);
    const eventSource = ref(false);

    // set check boxes on load
    if (props.check) {
      if (state.value.event_id_is_wildcard) {
        state.value.event_id = "*";
      }
      if (state.value.event_source) {
        eventSource.value = true;
      }
      if (state.value.event_message) {
        eventMessage.value = true;
      }
    }

    watch(eventMessage, () => {
      state.value.event_message = null;
    });

    watch(eventSource, () => {
      state.value.event_source = null;
    });

    function beforeSubmit() {
      // format check data for saving
      state.value.event_id_is_wildcard =
        state.value.event_id === "*" ? true : false;
      if (state.value.event_source === "") state.value.event_source = null;
      if (state.value.event_message === "") state.value.event_message = null;

      submit(onDialogOK);
    }

    return {
      // reactive data
      state,
      eventMessage,
      eventSource,
      loading,

      // non-reactive data
      failOptions,
      logNameOptions,
      failWhenOptions,
      severityOptions,

      // methods
      beforeSubmit,
      validateEventID,

      // quasar dialog
      dialogRef,
      onDialogHide,
    };
  },
};
</script>
