<template>
  <div class="space-y-2">
    <div
      v-for="(entry, index) in entries"
      :key="index"
      class="flex items-end gap-2"
    >
      <div class="w-1/3 space-y-1.5">
        <UiLabel class="text-xs">Feldname</UiLabel>
        <UiInput
          :model-value="entry.key"
          maxlength="100"
          :readonly="readonly"
          @update:model-value="(v) => change(index, 'key', v)"
        />
      </div>
      <div class="flex-1 space-y-1.5">
        <UiLabel class="text-xs">Wert</UiLabel>
        <UiInput
          :model-value="entry.value"
          maxlength="2000"
          :readonly="readonly"
          @update:model-value="(v) => change(index, 'value', v)"
        />
      </div>
      <UiButton
        v-if="!readonly"
        variant="ghost"
        size="icon"
        aria-label="Zusatzfeld entfernen"
        @click="remove(index)"
      >
        <Trash2 class="h-4 w-4" />
      </UiButton>
    </div>

    <UiButton
      v-if="!readonly"
      variant="outline"
      size="sm"
      :disabled="entries.length >= 50"
      @click="$emit('update:entries', [...entries, { key: '', value: '' }])"
    >
      <Plus class="h-4 w-4" /> Zusatzfeld
    </UiButton>
  </div>
</template>

<script setup lang="ts">
import { Plus, Trash2 } from "lucide-vue-next";
import UiButton from "@/components/ui/Button.vue";
import UiInput from "@/components/ui/Input.vue";
import UiLabel from "@/components/ui/Label.vue";

const props = defineProps<{
  entries: Array<{ key: string; value: string }>;
  readonly?: boolean;
}>();

const emit = defineEmits<{
  "update:entries": [value: Array<{ key: string; value: string }>];
}>();

function change(
  index: number,
  field: "key" | "value",
  value: string,
) {
  emit(
    "update:entries",
    props.entries.map((entry, i) =>
      i === index ? { ...entry, [field]: value } : entry,
    ),
  );
}

function remove(index: number) {
  emit(
    "update:entries",
    props.entries.filter((_, i) => i !== index),
  );
}
</script>