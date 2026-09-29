<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card style="min-width: 50vw">
      <q-bar>
        {{ agent.hostname }} Agent recovery
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <q-form @submit="sendRecovery">
        <CardHeader>
          <div class="q-gutter-sm">
            <q-radio dense v-model="state.mode" val="mesh" label="Mesh Agent" />
            <q-radio
              dense
              v-model="state.mode"
              val="tacagent"
              label="Tactical Agent"
            />
          </div>
        </CardHeader>
        <CardContent v-if="state.mode === 'mesh'">
          Fix issues with the Mesh Agent which handles take control and file
          browser.
        </CardContent>
        <CardFooter v-else-if="state.mode === 'tacagent'">
          Fix issues with the Tactical RMM Agent service.
        </CardFooter>
        <CardFooter class="justify-end">
          <UiButton variant="ghost" v-close-popup>Cancel</UiButton>
          <UiButton variant="ghost" :loading="loading" type="submit">Recover</UiButton>
        </CardFooter>
      </q-form>
    </Card>
  </q-dialog>
</template>

<script>
// composition imports
import { ref } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useDialogPluginComponent } from "quasar";
import { sendAgentRecovery } from "@/api/agents";
import { notifySuccess } from "@/utils/notify";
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
  name: "AgentRecovery",
  emits: [...useDialogPluginComponent.emits],
  props: {
    agent: !Object,
  },
  setup(props) {
    // setup quasar dialog plugin
    const { dialogRef, onDialogHide, onDialogOK } = useDialogPluginComponent();

    // agent recovery logic
    const state = ref({
      mode: "mesh",
    });

    const loading = ref(false);

    async function sendRecovery() {
      loading.value = true;
      try {
        const result = await sendAgentRecovery(
          props.agent.agent_id,
          state.value,
        );
        notifySuccess(result);
        onDialogOK();
      } catch (e) {
        console.error(e);
      }
      loading.value = false;
    }

    return {
      // reactive data
      state,
      loading,

      // methods
      sendRecovery,

      // dialog plugin
      dialogRef,
      onDialogHide,
    };
  },
};
</script>
