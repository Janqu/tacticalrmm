<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card class="q-dialog-plugin" style="min-width: 70vw">
      <div class="flex items-center gap-2 px-4 py-2 min-h-10 text-sm">
        {{ log.message }}
        <div class="flex-1 min-w-0" />
        <UiButton variant="ghost" size="icon" aria-label="close" v-close-popup><X class="h-4 w-4" /></UiButton>
      </div>
      <CardContent class="scroll" style="max-height: 65vh">
        <q-splitter v-model="splitterModel">
          <template v-slot:before>
            <div class="text-h6">Before</div>
            <pre>{{ JSON.stringify(log.before_value, null, 4) }}</pre>
          </template>

          <template v-slot:after>
            <div class="text-h6">After</div>
            <pre>{{ JSON.stringify(log.after_value, null, 4) }}</pre>
          </template>
        </q-splitter>

        <Separator class="my-4" />

        <div class="text-h6">Debug Info</div>
        <pre>{{ JSON.stringify(log.debug_info, null, 4) }}</pre>
      </CardContent>
      <CardFooter class="justify-end">
        <UiButton variant="ghost" v-close-popup>Cancel</UiButton>
      </CardFooter>
    </Card>
  </q-dialog>
</template>

<script>
import { useDialogPluginComponent } from "quasar";
import Separator from "@/components/ui/Separator.vue";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import UiButton from "@/components/ui/Button.vue";
export default {
  components: {



    UiButton,


    CardContent, CardFooter,

    Card,
    Separator,
  },
  name: "AuditLogDetail",
  emits: [...useDialogPluginComponent.emits],
  props: {
    log: !Object,
  },
  setup() {
    const { dialogRef, onDialogHide } = useDialogPluginComponent();

    return {
      // reactive data
      splitterModel: 50,

      // quasar dialog
      dialogRef,
      onDialogHide,
    };
  },
};
</script>
