<template>
  <q-dialog ref="dialogRef" @hide="onDialogHide" v-bind="dialogProps">
    <q-card
      v-if="!noCard"
      class="q-dialog-plugin qdt-dialog-card"
      :style="{ 'min-width': `${width}vw`, 'max-width': '95vw' }"
    >
      <q-card-section v-if="title" class="qdt-dialog-header">
        <div class="text-h6">{{ title }}</div>
        <q-space />
        <q-btn flat round dense icon="close" v-close-popup>
          <q-tooltip>Close</q-tooltip>
        </q-btn>
      </q-card-section>
      <q-separator v-if="title" />
      <div class="scroll qdt-dialog-body" :style="{ height: `${height}vh`, 'max-height': '85vh' }">
        <component
          :is="vuecomponent"
          v-bind="{ ...$attrs, ...componentProps }"
          @close="onDialogOK"
          @hide="onDialogHide"
        />
      </div>
    </q-card>
    <component
      v-else
      class="q-dialog-plugin"
      :is="vuecomponent"
      v-bind="{ ...$attrs, ...componentProps }"
    />
  </q-dialog>
</template>

<script>
import { useDialogPluginComponent } from "quasar";

export default {
  name: "DialogWrapper",
  emits: [...useDialogPluginComponent.emits],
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
    const { dialogRef, onDialogHide, onDialogOK, onDialogCancel } =
      useDialogPluginComponent();

    return {
      // quasar dialog plugin
      dialogRef,
      onDialogHide,
      onDialogOK,
      onDialogCancel,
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
