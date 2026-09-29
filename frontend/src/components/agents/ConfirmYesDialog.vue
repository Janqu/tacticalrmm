<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide" persistent>
    <Card class="q-dialog-plugin" style="min-width: 25vw; max-width: 70vw">
      <CardHeader class="text-h6">{{ title }}</CardHeader>

      <CardContent>
        Please type <span class="text-negative text-h5">yes</span> in the box
        below to confirm {{ actionVerb }} of
        <span class="text-negative text-h5">{{ hostname }}</span
        >.
      </CardContent>

      <CardFooter>
        <q-input
          v-model="model"
          autofocus
          label="Type yes to confirm"
          :rules="[(val) => (val || '').toLowerCase() === 'yes']"
        />
      </CardFooter>

      <CardFooter class="justify-end">
        <UiButton variant="ghost" @click="onDialogCancel">Cancel</UiButton>
        <q-btn
          :color="okColor"
          :label="okLabel"
          :disable="(model || '').toLowerCase() !== 'yes'"
          @click="onDialogOK()"
        />
      </CardFooter>
    </Card>
  </q-dialog>
</template>

<script setup>
import { ref } from "vue";
import { useDialogPluginComponent } from "quasar";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";

defineProps({
  hostname: { type: String, required: true },
  actionVerb: { type: String, required: true },
  title: { type: String, default: "Confirm action" },
  okLabel: { type: String, default: "Confirm" },
  okColor: { type: String, default: "negative" },
});

defineEmits([...useDialogPluginComponent.emits]);

const model = ref("");

const { dialogRef, onDialogHide, onDialogOK, onDialogCancel } =
  useDialogPluginComponent();
</script>
