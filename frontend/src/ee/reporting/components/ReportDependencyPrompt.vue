<!--
Copyright (c) 2023-present Amidaware Inc.
This file is subject to the EE License Agreement.
For details, see: https://license.tacticalrmm.com/ee
-->

<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card style="width: 400px">
      <q-bar>
        Select Report Dependencies
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup ><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>

      <CardContent v-for="(_, label) in dependencies" :key="label">
        <tactical-dropdown
          v-if="label === 'client'"
          v-model="dependencies[label]"
          :label="`${capitalize(label)}`"
          :options="clientOptions"
          outlined
          mapOptions
          filterable
        />

        <tactical-dropdown
          v-else-if="label === 'site'"
          v-model="dependencies[label]"
          :label="`${capitalize(label)}`"
          :options="siteOptions"
          outlined
          mapOptions
          filterable
        />

        <tactical-dropdown
          v-else-if="label === 'agent'"
          v-model="dependencies[label]"
          :label="`${capitalize(label)}`"
          :options="agentOptions"
          outlined
          mapOptions
          filterable
        />

        <q-input
          v-else
          v-model="dependencies[label]"
          :label="`${capitalize(label)}`"
          outlined
          dense
        />
      </CardContent>

      <CardFooter class="justify-end">
        <UiButton variant="ghost" v-close-popup >Cancel</UiButton>
        <UiButton variant="ghost" :loading="loading" @click="submit">Submit</UiButton>
      </CardFooter>
    </Card>
  </q-dialog>
</template>

<script setup lang="ts">
import { ref, reactive, onBeforeMount } from "vue";
import { useDialogPluginComponent } from "quasar";
import { notifyError } from "@/utils/notify";
import { capitalize } from "@/utils/format";
import { useAgentDropdown } from "@/composables/agents";
import { useClientDropdown, useSiteDropdown } from "@/composables/clients";

// ui imports
import TacticalDropdown from "@/components/ui/TacticalDropdown.vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { ReportDependencies } from "../types/reporting";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import UiButton from "@/components/ui/Button.vue";

// emits
defineEmits([...useDialogPluginComponent.emits]);

// props
const props = defineProps<{
  dependsOn: string[];
  values?: ReportDependencies;
}>();

// quasar dialog setup
const { dialogRef, onDialogHide, onDialogOK } = useDialogPluginComponent();

// setup dropdown options
const { agentOptions, getAgentOptions } = useAgentDropdown();
const { clientOptions, getClientOptions } = useClientDropdown();
const { siteOptions, getSiteOptions } = useSiteDropdown();

// logic
const dependencies = props.values
  ? reactive(props.values)
  : reactive<{ [x: string]: string | number | null }>({});

props.dependsOn.forEach((dep) => {
  if (!dependencies[dep]) dependencies[dep] = null;
});

const loading = ref(false);

function validate() {
  let valid = true;
  props.dependsOn.forEach((dep) => {
    if (!dependencies[dep]) valid = false;
  });

  return valid;
}

function submit() {
  if (validate()) onDialogOK(dependencies);
  else notifyError("All fields must have a value");
}

onBeforeMount(() => {
  if (props.dependsOn.includes("client")) {
    getClientOptions();
  }

  if (props.dependsOn.includes("site")) {
    getSiteOptions();
  }

  if (props.dependsOn.includes("agent")) {
    getAgentOptions();
  }
});
</script>
