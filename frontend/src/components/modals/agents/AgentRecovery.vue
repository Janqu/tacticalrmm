<template>
  <Card style="min-width: 50vw">
    <q-bar>
      {{ agent.hostname }} · Go-Agent neu starten
      <q-space />
      <Tooltip :content="&quot;Close&quot;">
        <template #trigger>
        <UiButton variant="ghost" size="icon" aria-label="close" @click="onDialogHide"><X class="h-4 w-4" /></UiButton>
        </template>
      </Tooltip>
    </q-bar>
    <q-form @submit="sendRecovery">
      <CardHeader>
        <div class="text-subtitle1">Go-Agent neu starten</div>
      </CardHeader>
      <CardContent>
        Startet den installierten Go-Agent-Dienst neu. Der Agent muss dafür
        online sein; bei einem offline gebliebenen oder fehlenden Agent ist
        eine manuelle Neuinstallation erforderlich.
      </CardContent>
      <CardFooter class="justify-end">
        <UiButton variant="ghost" @click="onDialogHide">Abbrechen</UiButton>
        <UiButton variant="ghost" :disabled="loading" type="submit">Go-Agent neu starten</UiButton>
      </CardFooter>
    </q-form>
  </Card>
</template>

<script>
// composition imports
import { ref } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useDialogComponent } from "@/composables/dialog";
import { sendAgentRecovery } from "@/api/agents";
import { notifySuccess, notifyWarning } from "@/utils/notify";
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
  emits: ["ok", "hide"],
  props: {
    agent: !Object,
  },
  setup(props) {
    // setup dialog host
    const { onDialogHide, onDialogOK } = useDialogComponent();

    // agent recovery logic
    const loading = ref(false);

    async function sendRecovery() {
      loading.value = true;
      try {
        const result = await sendAgentRecovery(
          props.agent.agent_id,
          { mode: "tacagent" },
        );
        if (result?.status === "offline_requires_reinstall") {
          notifyWarning("Der Go-Agent ist offline und muss manuell neu installiert werden.", 6000);
        } else {
          notifySuccess(result);
          onDialogOK();
        }
      } catch (e) {
        console.error(e);
      }
      loading.value = false;
    }

    return {
      // reactive data
      loading,

      // methods
      sendRecovery,

      // dialog host
      onDialogHide,
    };
  },
};
</script>
