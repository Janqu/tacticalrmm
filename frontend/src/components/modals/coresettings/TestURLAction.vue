<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card class="q-dialog-plugin" style="width: 80vw">
      <q-bar>
        Testing {{ urlAction.name }}
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>

      <CardHeader>
        <q-option-group
          v-model="runAgainst"
          :options="runAgainstOptions"
          inline
          dense
        />
      </CardHeader>

      <CardContent v-if="runAgainst === 'agent'">
        <tactical-dropdown
          v-model="agent"
          :options="agentOptions"
          label="Agents"
          mapOptions
          filterable
          dense
          filled
        />
      </CardContent>

      <CardContent v-else-if="runAgainst === 'site'">
        <tactical-dropdown
          v-model="site"
          :options="siteOptions"
          label="Sites"
          mapOptions
          filterable
          dense
          filled
        />
      </CardContent>

      <CardContent v-else-if="runAgainst === 'client'">
        <tactical-dropdown
          v-model="client"
          :options="clientOptions"
          label="Client"
          mapOptions
          filterable
          dense
          filled
        />
      </CardContent>

      <CardFooter style="height: 60vh" class="scroll">
        <div>
          URL:
          <code>{{ return_url }}</code>
        </div>
        <br />
        <div>
          Body
          <q-separator />
          <code>{{ return_request }}</code>
        </div>
        <br />
        <div>
          Response
          <q-separator />
          <code>{{ return_result }}</code>
        </div>
      </CardFooter>

      <CardFooter class="justify-end">
        <UiButton variant="ghost" v-close-popup>Close</UiButton>
        <UiButton variant="ghost" :loading="loading" @click="submit">Run</UiButton>
      </CardFooter>
    </Card>
  </q-dialog>
</template>

<script setup lang="ts">
// composition imports
import { ref, reactive, computed } from "vue";
import { useDialogPluginComponent } from "quasar";
import { useAgentDropdown } from "@/composables/agents";
import { useSiteDropdown, useClientDropdown } from "@/composables/clients";
import { runTestURLAction } from "@/api/core";
import { URLAction } from "@/types/core/urlactions";

// ui imports
import TacticalDropdown from "@/components/ui/TacticalDropdown.vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";

// define emits
defineEmits([...useDialogPluginComponent.emits]);

// define props
const props = defineProps<{ urlAction: URLAction }>();

// setup quasar
const { dialogRef, onDialogHide } = useDialogPluginComponent();

// setup dropdowns
const { agent, agentOptions } = useAgentDropdown({ onMount: true });
const { client, clientOptions } = useClientDropdown(true);
const { site, siteOptions } = useSiteDropdown(true);

const runAgainst = ref<"agent" | "site" | "client" | "none">("none");

const runAgainstOptions = [
  { label: "Agent", value: "agent" },
  { label: "Site", value: "site" },
  { label: "Client", value: "client" },
  { label: "None", value: "none" },
];
const loading = ref(false);

const runAgainstID = computed(() => {
  if (runAgainst.value === "agent") return agent.value;
  else if (runAgainst.value === "site") return site.value;
  else if (runAgainst.value === "client") return client.value;
  else return 0;
});
const state = reactive({
  pattern: props.urlAction.pattern,
  rest_body: props.urlAction.rest_body,
  rest_headers: props.urlAction.rest_headers,
  rest_method: props.urlAction.rest_method,
  run_instance_type: runAgainst,
  run_instance_id: runAgainstID,
});

const return_url = ref("");
const return_result = ref("");
const return_request = ref("");

async function submit() {
  loading.value = true;

  try {
    const { url, result, body } = await runTestURLAction(state);

    return_result.value = result;
    return_url.value = url;
    return_request.value = body;
  } catch (e) {
    console.error(e);
  } finally {
    loading.value = false;
  }
}
</script>
