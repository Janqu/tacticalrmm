<script setup lang="ts">
import { useNotify } from "@/composables/useNotify";
import { X, CircleAlert, CircleCheck, Info, AlertTriangle } from "lucide-vue-next";
import Button from "./Button.vue";

const { items, dismiss } = useNotify();
</script>

<template>
  <div class="pointer-events-none fixed top-4 right-4 z-50 flex w-96 max-w-[calc(100vw-2rem)] flex-col gap-2">
    <div
      v-for="item in items"
      :key="item.id"
      :class="[
        'pointer-events-auto flex items-center gap-3 rounded-lg border bg-card p-3 shadow-lg',
        item.variant === 'success' && 'border-emerald-500/50 bg-emerald-500/10',
        item.variant === 'warning' && 'border-amber-500/50 bg-amber-500/10',
        item.variant === 'destructive' && 'border-destructive/50 bg-destructive/10',
        item.variant === 'info' && 'border-sky-500/50 bg-sky-500/10',
      ]"
    >
      <CircleCheck v-if="item.variant === 'success'" class="h-4 w-4 text-emerald-600 dark:text-emerald-400" />
      <AlertTriangle v-else-if="item.variant === 'warning'" class="h-4 w-4 text-amber-600 dark:text-amber-400" />
      <CircleAlert v-else-if="item.variant === 'destructive'" class="h-4 w-4 text-destructive" />
      <Info v-else-if="item.variant === 'info'" class="h-4 w-4 text-sky-600 dark:text-sky-400" />
      <p class="flex-1 text-sm">{{ item.message }}</p>
      <Button variant="ghost" size="icon" aria-label="Schließen" @click="dismiss(item.id)">
        <X class="h-4 w-4" />
      </Button>
    </div>
  </div>
</template>
