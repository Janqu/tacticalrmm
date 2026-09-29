<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card class="q-dialog-plugin" style="min-width: 65vw">
      <q-bar>
        Script Test
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <CardContent style="height: 70vh" class="scroll">
        <div>
          Run Time:
          <code>{{ ret.execution_time }} seconds</code>
          <br />Return Code:
          <code>{{ ret.retcode }}</code>
          <br />
        </div>
        <br />
        <div v-if="ret.stdout">
          <script-output-copy-clip label="Standard Output" :data="ret.stdout" />
          <q-separator />
          <pre>{{ ret.stdout }}</pre>
        </div>
        <div v-if="ret.stderr">
          <script-output-copy-clip label="Standard Error" :data="ret.stderr" />
          <q-separator />
          <pre>{{ ret.stderr }}</pre>
        </div>
        <q-inner-loading :showing="loading" />
      </CardContent>
    </Card>
  </q-dialog>
</template>

<script>
// composition imports
import { ref, onMounted } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { testScript, testScriptOnServer } from "@/api/scripts";
import { useDialogPluginComponent } from "quasar";
import ScriptOutputCopyClip from "@/components/scripts/ScriptOutputCopyClip.vue";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import UiButton from "@/components/ui/Button.vue";

export default {
  name: "TestScriptModal",
  components: {



    UiButton,


    CardContent,

    Card,
    ScriptOutputCopyClip,
  
    Tooltip,},
  emits: [...useDialogPluginComponent.emits],
  props: {
    script: !Object,
    agent: !String,
    ctx: !String,
  },
  setup(props) {
    // setup quasar dialog plugin
    const { dialogRef, onDialogHide } = useDialogPluginComponent();

    // main run script functionality
    const ret = ref({
      execution_time: "",
      retcode: "",
      stdout: "",
      stderr: "",
    });
    const loading = ref(false);

    async function runTestScript() {
      loading.value = true;
      const data = {
        code: props.script.script_body,
        timeout: props.script.default_timeout,
        args: props.script.args,
        shell: props.script.shell,
        run_as_user: props.script.run_as_user,
        env_vars: props.script.env_vars,
      };
      try {
        if (props.ctx === "server") {
          ret.value = await testScriptOnServer(data);
        } else {
          ret.value = await testScript(props.agent, data);
        }
      } catch (e) {
        console.error(e);
      }
      loading.value = false;
    }

    onMounted(runTestScript);

    return {
      // reactive data
      ret,
      loading,

      // methods
      runTestScript,

      // quasar dialog plugin
      dialogRef,
      onDialogHide,
    };
  },
};
</script>
