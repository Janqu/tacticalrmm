<template>
  <Card style="min-width: 320px; max-width: 500px">
    <CardHeader class="text-base font-semibold tracking-tight">
      {{ title }}
    </CardHeader>
    <CardContent class="row items-center gap-3 flex-nowrap">
      <component
        v-if="icon"
        :is="icon"
        :size="32"
        :class="iconColor ? '' : 'text-muted-foreground'"
        :style="iconColor ? { color: iconColor } : undefined"
      />
      <div>{{ message }}</div>
    </CardContent>
    <Separator />
    <CardFooter class="justify-end">
      <template v-if="type === 'confirm'">
        <UiButton variant="ghost" @click="onDialogCancel">No</UiButton>
        <UiButton variant="default" @click="onDialogOK">Yes</UiButton>
      </template>
      <template v-else>
        <UiButton variant="default" @click="onDialogOK">OK</UiButton>
      </template>
    </CardFooter>
  </Card>
</template>

<script setup lang="ts">
import type { Component } from "vue";
import { useDialogComponent } from "@/composables/dialog";
import Card from "@/components/ui/Card.vue";
import CardContent from "@/components/ui/CardContent.vue";
import CardFooter from "@/components/ui/CardFooter.vue";
import CardHeader from "@/components/ui/CardHeader.vue";
import Separator from "@/components/ui/Separator.vue";
import UiButton from "@/components/ui/Button.vue";

defineProps<{
  title: string;
  message: string;
  type?: "warning" | "confirm";
  icon?: Component;
  iconColor?: string;
}>();

const { onDialogOK, onDialogCancel } = useDialogComponent();
</script>
