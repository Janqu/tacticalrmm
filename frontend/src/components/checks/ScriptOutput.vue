<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card class="q-dialog-plugin" style="min-width: 70vw">
      <q-bar>
        Script Output
        <q-space />
        <Tooltip :content="&quot;Close&quot;">
          <template #trigger>
          <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
          </template>
        </Tooltip>
      </q-bar>
      <CardContent style="height: 70vh" class="scroll">
        <div>
          Last Run:
          <code>{{ formatDate(scriptInfo.last_run) }}</code>
          <br />Run Time:
          <code>{{ scriptInfo.execution_time }} seconds</code>
          <br />Return Code:
          <code>{{ scriptInfo.retcode }}</code>
          <br />
        </div>
        <br />
        <div v-if="scriptInfo.stdout">
          <script-output-copy-clip
            label="Standard Output"
            :data="scriptInfo.stdout"
          />
          <q-separator />
          <pre>{{ scriptInfo.stdout }}</pre>
        </div>
        <div v-if="scriptInfo.stderr">
          <script-output-copy-clip
            label="Standard Error"
            :data="scriptInfo.stderr"
          />
          <q-separator />
          <pre>{{ scriptInfo.stderr }}</pre>
        </div>
      </CardContent>
      <CardFooter class="justify-end">
        <UiButton variant="ghost" v-close-popup>Cancel</UiButton>
      </CardFooter>
    </Card>
  </q-dialog>
</template>

<script>
// composition imports
import { computed } from "vue";
import Tooltip from "@/components/ui/Tooltip.vue";
import { useDialogPluginComponent } from "quasar";

import ScriptOutputCopyClip from "@/components/scripts/ScriptOutputCopyClip.vue";
import { useConfigStore } from "@/stores";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import Card from "@/components/ui/Card.vue";
import UiButton from "@/components/ui/Button.vue";

export default {
  name: "ScriptOutput",
  components: {



    UiButton,


    Card,

    CardContent, CardFooter,
    ScriptOutputCopyClip,
  
    Tooltip,},
  emits: [...useDialogPluginComponent.emits],
  props: { scriptInfo: !Object },
  setup() {
    // setup vuex
    const formatDate = computed(() => useConfigStore().formatDate);

    // quasar dialog setup
    const { dialogRef, onDialogHide } = useDialogPluginComponent();

    return {
      // methods
      formatDate,

      // quasar dialog
      dialogRef,
      onDialogHide,
    };
  },
};
</script>
