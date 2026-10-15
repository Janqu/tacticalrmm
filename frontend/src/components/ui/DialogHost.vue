<script setup lang="ts">
import { provide } from "vue";
import { DialogContent, DialogOverlay, DialogPortal, DialogRoot } from "reka-ui";
import {
  dialogIdKey,
  dismissDialog,
  resolveDialog,
  type OpenDialog,
} from "@/composables/dialog";
import { cn } from "@/lib/utils";

// One host per open dialog, so the id can be provided in setup: provide() is
// per component instance and cannot be called inside a v-for in a template.
const props = defineProps<{ dialog: OpenDialog }>();

provide(dialogIdKey, props.dialog.id);

function onOpenChange(open: boolean) {
  if (!open) dismissDialog(props.dialog.id);
}

// Clicking outside and pressing Escape are separate decisions, as they were in
// Quasar: persistent only holds the dialog against a click outside.
function blockOutside(event: Event) {
  if (props.dialog.persistent) event.preventDefault();
}

function blockEscape(event: Event) {
  if (props.dialog.noEscapeDismiss) event.preventDefault();
}
</script>

<template>
  <DialogRoot :open="true" :modal="true" @update:open="onOpenChange">
    <DialogPortal>
      <DialogOverlay class="fixed inset-0 z-[6000] bg-black/60 backdrop-blur-sm" />
      <DialogContent
        :class="
          cn(
            'fixed left-1/2 top-1/2 z-[6001] flex max-h-[92vh] -translate-x-1/2 -translate-y-1/2 flex-col overflow-hidden rounded-xl border bg-background shadow-lg focus:outline-none',
            dialog.maximized ? 'h-[94vh] w-[96vw]' : 'max-w-[95vw]',
          )
        "
        :style="
          dialog.maximized
            ? undefined
            : { width: dialog.width || undefined, height: dialog.height || undefined }
        "
        @escape-key-down="blockEscape"
        @pointer-down-outside="blockOutside"
        @interact-outside="blockOutside"
      >
        <!-- The mounted component keeps emitting what it emitted under Quasar:
             ok, close and hide all end up resolving or dismissing this entry. -->
        <component
          :is="dialog.component"
          v-bind="dialog.props"
          class="min-h-0 flex-1 overflow-auto"
          @ok="(payload?: unknown) => resolveDialog(dialog.id, payload)"
          @close="dismissDialog(dialog.id)"
          @hide="dismissDialog(dialog.id)"
        />
      </DialogContent>
    </DialogPortal>
  </DialogRoot>
</template>
