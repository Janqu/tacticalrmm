<template>
  <Card class="q-dialog-plugin" :style="dialogStyle">
    <CardHeader class="flex items-center gap-2">
      <span class="text-base font-semibold tracking-tight">{{ title }}</span>
      <div class="flex-1 min-w-0" />
      <UiButton
        variant="ghost"
        size="icon"
        aria-label="Copy to Clipboard"
        @click="copyOutput(message)"
      >
        <ClipboardCopy class="h-4 w-4" />
      </UiButton>
    </CardHeader>

    <CardContent>
      <pre class="q-pa-sm">{{ message }}</pre>
    </CardContent>

    <CardFooter class="justify-end">
      <UiButton variant="brand" type="button" @click="onOKClick">OK</UiButton>
    </CardFooter>
  </Card>
</template>

<script setup>
import { useDialogComponent } from "@/composables/dialog";
import { ClipboardCopy } from "lucide-vue-next";
import { copyOutput } from "@/utils/helpers";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import UiButton from "@/components/ui/Button.vue";

// eslint-disable-next-line @typescript-eslint/no-unused-vars
const props = defineProps({
  title: {
    type: String,
    required: true,
  },
  dialogStyle: {
    type: [String, Object],
    default: () => ({}),
  },
  message: {
    type: String,
    default: "",
  },
});

defineEmits(["ok", "hide"]);

// eslint-disable-next-line @typescript-eslint/no-unused-vars
const { onDialogOK } = useDialogComponent();

function onOKClick() {
  onDialogOK();
}
</script>

<style>
pre {
  font-family: monospace;
  white-space: pre-wrap;
}
</style>
