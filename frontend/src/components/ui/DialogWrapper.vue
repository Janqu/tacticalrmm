<template>
  <Card
    v-if="!noCard"
    class="q-dialog-plugin qdt-dialog-card"
    :style="{ 'min-width': `${width}vw`, 'max-width': '95vw' }"
  >
    <div v-if="title" class="qdt-dialog-header">
      <div class="text-base font-semibold tracking-tight">{{ title }}</div>
      <div class="flex-1 min-w-0" />
      <UiButton variant="ghost" size="icon" aria-label="Close" @click="onDialogHide">
        <X class="h-4 w-4" />
      </UiButton>
    </div>
    <Separator v-if="title" />
    <div class="scroll qdt-dialog-body" :style="{ height: `${height}vh`, 'max-height': '85vh' }">
      <component
        :is="vuecomponent"
        v-bind="{ ...$attrs, ...componentProps }"
        @close="onDialogOK"
        @hide="onDialogHide"
      />
    </div>
  </Card>
  <component
    v-else
    class="q-dialog-plugin"
    :is="vuecomponent"
    v-bind="{ ...$attrs, ...componentProps }"
  />
</template>

<script>
import { useDialogComponent } from "@/composables/dialog";
import { X } from "lucide-vue-next";
import Card from "@/components/ui/Card.vue";
import Separator from "@/components/ui/Separator.vue";
import UiButton from "@/components/ui/Button.vue";

export default {
  name: "DialogWrapper",
  emits: ["ok", "hide"],
  components: { Card, Separator, UiButton, X },
  props: {
    vuecomponent: {},
    title: String,
    width: {
      type: String,
      default: "50",
    },
    height: {
      type: String,
      default: "50",
    },
    noCard: {
      type: Boolean,
      default: false,
    },
    componentProps: Object,
    dialogProps: Object,
  },
  inheritAttrs: false,
  setup() {
    const { onDialogHide, onDialogOK } = useDialogComponent();

    return {
      // dialog plugin
      onDialogHide,
      onDialogOK,
    };
  },
};
</script>

<style scoped>
.qdt-dialog-card {
  border-radius: 12px;
  overflow: hidden;
}

.qdt-dialog-header {
  display: flex;
  align-items: center;
  padding: 0.75rem 1rem;
  min-height: 52px;
}

.qdt-dialog-body {
  padding: 1rem;
}
</style>
