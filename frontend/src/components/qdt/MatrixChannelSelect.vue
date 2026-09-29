<template>
  <div class="space-y-1.5">
    <UiLabel>Matrix-Alarmkanäle</UiLabel>
    <select
      multiple
      :value="modelValue || []"
      class="flex h-auto min-h-[2.25rem] w-full flex-wrap items-center gap-1 rounded-md border border-input bg-background px-2 py-1 text-sm shadow-xs focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background"
      :disabled="loading"
      :aria-invalid="!!error"
      @change="onChange"
    >
      <option v-if="loading" disabled>Kanäle werden geladen…</option>
      <option
        v-for="opt in options"
        :key="opt.value"
        :value="opt.value"
        :disabled="opt.disabled"
      >
        {{ opt.label }}
      </option>
    </select>
    <div v-if="selectedLabels.length" class="flex flex-wrap gap-1.5">
      <Badge
        v-for="label in selectedLabels"
        :key="label"
        variant="secondary"
        class="font-mono"
      >
        #{{ label }}
      </Badge>
    </div>
    <p v-if="error" class="text-xs text-destructive">{{ error }}</p>
    <p v-else class="text-xs text-muted-foreground">
      Zusätzlich zu E-Mail/SMS. Konfiguration unter Einstellungen → Matrix-Kanäle.
    </p>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import axios from "axios";
import UiLabel from "@/components/ui/Label.vue";
import Badge from "@/components/ui/Badge.vue";

interface ChannelOption {
  value: number;
  label: string;
  disabled?: boolean;
}

const props = defineProps<{
  modelValue?: number[];
}>();

const emit = defineEmits<{
  "update:modelValue": [value: number[]];
}>();

const options = ref<ChannelOption[]>([]);
const loading = ref(false);
const error = ref("");

onMounted(async () => {
  loading.value = true;
  try {
    const { data } = await axios.get("/alerts/channels/options/");
    options.value = data.map((c: { id: number; name: string; enabled: boolean }) => ({
      value: c.id,
      label: c.name + (c.enabled ? "" : " (deaktiviert)"),
      disabled: !c.enabled,
    }));
  } catch {
    error.value = "Kanäle konnten nicht geladen werden.";
  } finally {
    loading.value = false;
  }
});

function onChange(event: Event) {
  const target = event.target as HTMLSelectElement;
  const selected = Array.from(target.selectedOptions).map((o) => Number(o.value));
  emit("update:modelValue", selected);
}

const selectedLabels = computed(() => {
  const set = new Set(props.modelValue ?? []);
  return options.value
    .filter((o) => set.has(o.value))
    .map((o) => o.label);
});
</script>