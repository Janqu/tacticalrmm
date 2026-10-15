<template>
  <Card class="q-dialog-plugin" style="min-width: 320px; max-width: 500px">
    <CardHeader class="text-base font-semibold tracking-tight">
      {{ title }}
    </CardHeader>
    <CardContent>{{ message }}</CardContent>
    <CardFooter class="justify-end">
      <UiButton variant="ghost" @click="onDialogCancel">No</UiButton>
      <UiButton :variant="okVariant" @click="onDialogOK">{{ okLabel }}</UiButton>
    </CardFooter>
  </Card>
</template>

<script setup>
import { useDialogComponent } from "@/composables/dialog";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";

defineProps({
  title: { type: String, required: true },
  message: { type: String, required: true },
  okLabel: { type: String, default: "Yes" },
  okVariant: {
    type: String,
    default: "destructive",
    validator: (value) => ["default", "destructive"].includes(value),
  },
});

defineEmits(["ok", "hide"]);

const { onDialogOK, onDialogCancel } = useDialogComponent();
</script>