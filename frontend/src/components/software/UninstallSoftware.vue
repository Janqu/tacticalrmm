<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide">
    <Card class="q-dialog-plugin" style="width: 50vw; max-width: 50vw">
      <CardHeader>
        <div class="text-h6">Uninstalling {{ softwareName }}</div>
      </CardHeader>

      <CardFooter class="pt-0">
        <p>Confirm or edit the uninstall command:</p>
        <q-input class="mb-4" dense v-model="uninstallString" />
        <q-input
          style="max-width: 100px"
          label="Timeout (seconds)"
          type="number"
          v-model.number="timeout"
          dense
          :rules="[(val) => !!val || 'Timeout is required']"
        />
        <q-checkbox v-model="run_as_user" label="Run as user" class="mt-2" />
      </CardFooter>

      <CardFooter class="justify-end">
        <UiButton variant="ghost" @click="onDialogCancel">Cancel</UiButton>
        <UiButton variant="default" @click="onOKClick">Uninstall</UiButton>
      </CardFooter>
    </Card>
  </q-dialog>
</template>

<script setup>
import { ref } from "vue";
import { useDialogPluginComponent } from "quasar";
import Card from "@/components/ui/Card.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";

const props = defineProps({
  softwareName: String,
  initialUninstallString: String,
});

defineEmits([...useDialogPluginComponent.emits]);

const { dialogRef, onDialogHide, onDialogOK, onDialogCancel } =
  useDialogPluginComponent();

const uninstallString = ref(props.initialUninstallString);
const run_as_user = ref(false);
const timeout = ref(1800);

function onOKClick() {
  onDialogOK({
    uninstallString: uninstallString.value,
    run_as_user: run_as_user.value,
    timeout: timeout.value,
  });
}
</script>
