<template>
  <q-card class="q-dialog-plugin" :style="dialogStyle">
    <q-card-section class="row items-center q-pb-none">
      <div class="text-h6">{{ title }}</div>
    </q-card-section>
    <q-card-section>
      <div>
        <strong>Categories:</strong>
        {{ categories.join(", ") }}
      </div>
      <div class="q-mt-md">
        <strong>Description</strong>
        <div
          v-for="(para, i) in descriptionParagraphs"
          :key="i"
          class="q-mt-xs"
        >
          {{ para }}
        </div>
      </div>
      <div class="q-mt-md">
        <strong>Support URLs</strong>
        <div v-for="url in supportUrls" :key="url" class="q-mt-xs">
          <a :href="url" target="_blank" rel="noopener" :class="linkClass">{{
            url
          }}</a>
        </div>
      </div>
    </q-card-section>
    <q-card-actions align="right">
      <q-btn label="OK" @click="onDialogOK" />
    </q-card-actions>
  </q-card>
</template>

<script setup>
import { computed } from "vue";
import { useQuasar } from "quasar";
import { useDialogComponent } from "@/composables/dialog";

const $q = useQuasar();

const props = defineProps({
  title: { type: String, required: true },
  dialogStyle: { type: [String, Object], default: () => ({}) },
  categories: { type: Array, default: () => [] },
  description: { type: String, default: "" },
  supportUrls: { type: Array, default: () => [] },
});

defineEmits(["ok", "hide"]);

const { onDialogOK } = useDialogComponent();

const descriptionParagraphs = computed(() =>
  props.description
    .split(/\. +/)
    .map((para) => (para.endsWith(".") ? para : para + ".")),
);

const linkClass = computed(() =>
  $q.dark.isActive ? "text-white" : "text-primary",
);
</script>
