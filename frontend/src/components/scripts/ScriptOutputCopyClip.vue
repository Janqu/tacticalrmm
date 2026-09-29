<template>
  <div class="row q-gutter-sm items-center">
    <div class="col-auto">{{ label }}</div>
    <div class="col-auto">
      <Tooltip :content="&quot;Copy to Clipboard&quot;">
        <template #trigger>
        <UiButton variant="ghost" size="icon" aria-label="content_copy" @click="copyText"><Copy class="h-4 w-4" /></UiButton>
        </template>
      </Tooltip>
    </div>
  </div>
</template>

<script setup lang="ts">
import { copyOutput } from "@/utils/helpers";

import Tooltip from "@/components/ui/Tooltip.vue";
import UiButton from "@/components/ui/Button.vue";
const props = defineProps({
  label: String,
  data: {
    type: String,
    required: true,
  },
});

const copyText = () => {
  copyOutput(props.data);
};
</script>
