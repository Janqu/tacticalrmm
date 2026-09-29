<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card class="q-dialog-plugin" style="width: 60vw">
      <q-bar>
        {{ check ? `Edit Ping Check` : "Add Ping Check" }}
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>

      <q-form @submit.prevent="submit(onDialogOK)">
        <div style="max-height: 70vh" class="scroll">
          <CardHeader>
            <q-input
              outlined
              dense
              v-model="state.name"
              label="Descriptive Name"
              :rules="[(val) => !!val || '*Required']"
            />
          </CardHeader>
          <CardContent>
            <q-input
              dense
              outlined
              v-model="state.ip"
              label="Hostname or IP"
              :rules="[(val) => !!val || '*Required']"
            />
          </CardContent>
          <CardContent>
            <q-select
              outlined
              dense
              options-dense
              emit-value
              map-options
              v-model="state.alert_severity"
              :options="severityOptions"
              label="Alert Severity"
            />
          </CardContent>
          <CardContent>
            <q-select
              outlined
              dense
              options-dense
              map-options
              emit-value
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
import { useDialogPluginComponent } from "quasar";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useCheckModal } from "@/composables/checks";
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
  name: "PingCheck",
  emits: [...useDialogPluginComponent.emits],
  props: {
    check: Object,
    parent: Object, // {agent: agent.agent_id} or {policy: policy.id}
  },
  setup(props) {
    // setup quasar dialog
    const { dialogRef, onDialogHide, onDialogOK } = useDialogPluginComponent();

    // check logic
    const { state, loading, submit, failOptions, severityOptions } =
      useCheckModal({
        editCheck: props.check,
        initialState: {
          ...props.parent,
          check_type: "ping",
          name: null,
          ip: null,
          alert_severity: "warning",
          fails_b4_alert: 1,
          run_interval: 0,
        },
      });

    return {
      // reactive data
      state,
      loading,

      // non-reactive data
      failOptions,
      severityOptions,

      // methods
      submit,

      // quasar dialog
      dialogRef,
      onDialogHide,
      onDialogOK,
    };
  },
};
</script>
