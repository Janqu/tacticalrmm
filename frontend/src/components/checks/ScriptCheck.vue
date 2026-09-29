<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card class="q-dialog-plugin" style="width: 60vw">
      <q-bar>
        {{ check ? `Edit Script Check` : "Add Script Check" }}
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <CardHeader v-if="filterByPlatformOptions.length === 0">
        <p>You need to upload a script first</p>
        <p>Settings -> Script Manager</p>
      </CardHeader>

      <q-form v-else @submit.prevent="submit(onDialogOK)">
        <CardContent>
          <tactical-dropdown
            :rules="[(val) => !!val || '*Required']"
            outlined
            v-model="state.script"
            :options="filterByPlatformOptions"
            label="Select script"
            mapOptions
            :disable="!!check"
            filterable
          />
        </CardContent>
        <CardContent>
          <q-select
            dense
            label="Script Arguments (press Enter after typing each argument)"
            filled
            v-model="state.script_args"
            use-input
            use-chips
            multiple
            hide-dropdown-icon
            new-value-mode="add"
          />
        </CardContent>
        <CardContent>
          <q-select
            dense
            :label="envVarsLabel"
            filled
            v-model="state.env_vars"
            use-input
            use-chips
            multiple
            hide-dropdown-icon
            new-value-mode="add"
          />
        </CardContent>
        <CardContent>
          <tactical-dropdown
            label="Informational return codes (press Enter after typing each code)"
            filled
            v-model="state.info_return_codes"
            multiple
            hide-dropdown-icon
            use-input
            input-debounce="0"
            new-value-mode="add-unique"
            @new-value="validateRetcode"
          />
        </CardContent>
        <CardContent>
          <tactical-dropdown
            label="Warning return codes (press Enter after typing each code)"
            filled
            v-model="state.warning_return_codes"
            use-input
            multiple
            hide-dropdown-icon
            input-debounce="0"
            new-value-mode="add-unique"
            @new-value="validateRetcode"
          />
        </CardContent>
        <CardContent>
          <tactical-dropdown
            label="Success return codes (press Enter after typing each code)"
            filled
            v-model="state.success_return_codes"
            use-input
            multiple
            hide-dropdown-icon
            input-debounce="0"
            new-value-mode="add-unique"
            @new-value="validateRetcode"
          />
        </CardContent>
        <CardContent>
          <q-input
            outlined
            dense
            v-model.number="state.timeout"
            label="Script Timeout (seconds)"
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
import { useCheckModal } from "@/composables/checks";
import { useScriptDropdown } from "@/composables/scripts";
import { validateRetcode } from "@/utils/validation";
import { envVarsLabel } from "@/constants/constants";

// ui imports
import TacticalDropdown from "@/components/ui/TacticalDropdown.vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";

export default {
  components: {


 UiButton,

 CardHeader, CardContent, CardFooter,
 Card, TacticalDropdown ,
    Tooltip,},
  name: "ScriptCheck",
  emits: [...useDialogPluginComponent.emits],
  props: {
    check: Object,
    parent: Object, // {agent: agent.agent_id} or {policy: policy.id}
    plat: String,
  },
  setup(props) {
    // setup quasar dialog
    const { dialogRef, onDialogHide, onDialogOK } = useDialogPluginComponent();

    // setup script dropdown
    const {
      script,
      filterByPlatformOptions,
      defaultTimeout,
      defaultArgs,
      defaultEnvVars,
    } = useScriptDropdown({
      script: props.check ? props.check.script : undefined,
      plat: props.plat,
      onMount: true,
    });

    // check logic
    const { state, loading, submit, failOptions, severityOptions } =
      useCheckModal({
        editCheck: props.check,
        initialState: {
          ...props.parent,
          script,
          script_args: defaultArgs,
          env_vars: defaultEnvVars,
          timeout: defaultTimeout,
          check_type: "script",
          fails_b4_alert: 1,
          info_return_codes: [],
          warning_return_codes: [],
          success_return_codes: [],
          run_interval: 0,
        },
      });

    return {
      // reactive data
      state,
      loading,

      // non-reactive data
      failOptions,
      filterByPlatformOptions,
      severityOptions,
      envVarsLabel,

      // methods
      submit,
      validateRetcode,

      // quasar dialog
      dialogRef,
      onDialogHide,
      onDialogOK,
    };
  },
};
</script>
