<template>
  <Card class="dialog-plugin" style="min-width: 30vw">
    <q-bar>
      Schedule reboot on {{ agent.hostname }}
      <q-space />
      <Tooltip :content="&quot;Close&quot;">
        <template #trigger>
        <UiButton variant="ghost" size="icon" aria-label="close" @click="onDialogHide"><X class="h-4 w-4" /></UiButton>
        </template>
      </Tooltip>
    </q-bar>
    <CardContent>
      <q-input
        type="datetime-local"
        dense
        label="Reboot time"
        stack-label
        filled
        v-model="state.datetime"
        hint="Uses the agent's local time zone"
      />
    </CardContent>
    <CardFooter class="justify-end">
      <UiButton variant="ghost" @click="onDialogHide">Cancel</UiButton>
      <UiButton variant="ghost" :loading="loading" @click="scheduleReboot">Schedule Reboot</UiButton>
    </CardFooter>
  </Card>
</template>

<script>
// composition imports
import { ref } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useQuasar, date } from "quasar";
import { useDialogComponent } from "@/composables/dialog";
import { scheduleAgentReboot } from "@/api/agents";
import { formatDateInputField } from "@/utils/format";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import UiButton from "@/components/ui/Button.vue";

export default {
  components: {


 UiButton,

 CardContent, CardFooter,
 Card, Tooltip },
  name: "RebootLater",
  emits: ["ok", "hide"],
  props: {
    agent: !Object,
  },
  setup(props) {
    // setup dialog host
    const { onDialogHide, onDialogOK } = useDialogComponent();
    const $q = useQuasar();

    // setup reboot later logic
    const state = ref({
      datetime: formatDateInputField(date.addToDate(Date.now(), { hours: 1 })),
    });
    const loading = ref(false);

    async function scheduleReboot() {
      loading.value = true;

      try {
        const ret = await scheduleAgentReboot(
          props.agent.agent_id,
          state.value,
        );
        $q.dialog({
          title: "Reboot pending",
          style: "width: 40vw",
          message: `A reboot has been scheduled for ${ret.time} on ${props.agent.hostname}. It can be cancelled from the Pending Actions menu until the scheduled time.`,
        }).onDismiss(onDialogOK);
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
      scheduleReboot,

      // dialog host
      onDialogHide,
    };
  },
};
</script>
