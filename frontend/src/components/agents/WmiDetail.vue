<template>
  <div class="scroll" :style="{ 'max-height': tabHeight - 10 }">
    <div v-for="i in info" :key="i + uid()">
      <div v-for="j in i" :key="j + uid()">
        <div v-for="(v, k) in j" :key="v + uid()">
          <span class="text-overline">{{ k }}:</span>
          <q-badge color="primary" class="ml-2 text-caption">{{
            v
          }}</q-badge>
          <UiButton variant="ghost" size="sm" v-if="!!v" class="ml-1" @click="copyValueToClip(v)"><Copy class="h-4 w-4" /><q-tooltip>Copy to Clipboard</q-tooltip></UiButton>
        </div>
      </div>
      <Separator v-if="info.length > 1" />
    </div>
  </div>
</template>

<script>
import { copyToClipboard } from "quasar";
import { notifySuccess } from "@/utils/notify";
// composition imports
import { computed } from "vue";
import { uid } from "quasar";
import { useDashboardStore } from "@/stores";
import Separator from "@/components/ui/Separator.vue";
import UiButton from "@/components/ui/Button.vue";

export default {
  components: {

    UiButton,
    Separator,
  },
  name: "WmiDetail",
  props: { info: !Object },
  setup() {
    // setup vuex
    const tabHeight = computed(() => useDashboardStore().tabHeight);

    function copyValueToClip(val) {
      copyToClipboard(val).then(() => {
        notifySuccess("Copied to clipboard");
      });
    }

    return {
      tabHeight,
      uid,
      copyValueToClip,
    };
  },
};
</script>
