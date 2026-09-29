<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card class="q-dialog-plugin" style="width: 60vw">
      <q-bar>
        {{ check ? `Edit Service Check` : "Add Service Check" }}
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
              <!-- policy check, either choose from a list of default services or enter manually -->           <q-radio
              v-if="isPolicy && !check"
              v-model="state.svc_policy_mode"
              val="default"
              label="Choose from defaults"
            />
            <q-radio
              v-if="isPolicy && !check"
              v-model="state.svc_policy_mode"
              val="manual"
              label="Enter manually"
            />
            <q-select
              v-if="isPolicy && state.svc_policy_mode === 'default' && !check"
              :rules="[(val) => !!val || '*Required']"
              dense
              options-dense
              outlined
              v-model="state.svc_name"
              :options="serviceOptions"
              label="Service"
              map-options
              emit-value
              :disable="!!check"
            />
            <q-input
              v-if="isPolicy && state.svc_policy_mode === 'manual'"
              :rules="[(val) => !!val || '*Required']"
              outlined
              dense
              v-model="state.svc_name"
              label="Service Name"
            />
            <q-input
              v-if="isPolicy && state.svc_policy_mode === 'manual'"
              :rules="[(val) => !!val || '*Required']"
              outlined
              dense
              v-model="state.svc_display_name"
              label="Display Name"
            />
              <!-- agent check -->             <!-- disable selection if editing -->           <q-select
              v-if="isAgent"
              :rules="[(val) => !!val || '*Required']"
              dense
              options-dense
              outlined
              v-model="state.svc_name"
              :options="serviceOptions"
              label="Service"
              map-options
              emit-value
              :disable="!!check"
            />
          </CardHeader>
          <CardContent>
            <q-checkbox
              v-model="state.pass_if_start_pending"
              label="PASS if service is in 'Start Pending' mode"
            />
            <br />
            <q-checkbox
              v-model="state.pass_if_svc_not_exist"
              label="PASS if service doesn't exist"
            />
            <br />
            <q-checkbox
              v-model="state.restart_if_stopped"
              label="Restart service if it's stopped"
            />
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
              dense
              outlined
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
import { computed, watch } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useDialogPluginComponent } from "quasar";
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
  name: "WinSvcCheck",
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
      severityOptions,
      serviceOptions,
    } = useCheckModal({
      editCheck: props.check,
      initialState: {
        ...props.parent,
        check_type: "winsvc",
        svc_name: null,
        svc_display_name: null,
        svc_policy_mode: null,
        pass_if_start_pending: false,
        pass_if_svc_not_exist: false,
        restart_if_stopped: false,
        fails_b4_alert: 1,
        alert_severity: "warning",
        run_interval: 0,
      },
    });

    watch(
      () => state.value.svc_name,
      () => {
        // prevent error when in manual mode
        try {
          state.value.svc_display_name = serviceOptions.value.find(
            (i) => i.value === state.value.svc_name
          ).label;
        } catch {}
      }
    );

    watch(
      () => state.value.svc_policy_mode,
      () => {
        state.value.svc_name = null;
        state.value.svc_display_name = null;
      }
    );

    const isPolicy = computed(() => {
      if (props.check) return !!props.check.policy;
      else return !!props.parent.policy;
    });

    const isAgent = computed(() => {
      if (props.check) return !!props.check.agent;
      else return !!props.parent.agent;
    });

    return {
      // reactive data
      state,
      loading,
      isPolicy,
      isAgent,

      // non-reactive data
      failOptions,
      severityOptions,
      serviceOptions,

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
