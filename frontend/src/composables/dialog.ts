import { inject, markRaw, ref, type Component, type InjectionKey } from "vue";

// Replacement for Quasar's Dialog plugin. The names handed back to a dialog
// component are deliberately the same as useDialogPluginComponent's, so a
// migrated component only loses its <q-dialog> shell: everything it does with
// onDialogOK, onDialogHide and onDialogCancel keeps working unchanged.

export interface DialogOptions {
  componentProps?: Record<string, unknown>;
  // Quasar's persistent: a click outside does not close it. Escape still does,
  // unless noEscapeDismiss is set as well — the two were separate props there,
  // and two dialogs relied on exactly that combination.
  persistent?: boolean;
  noEscapeDismiss?: boolean;
  maximized?: boolean;
  width?: string;
  height?: string;
}

export interface DialogHandle {
  onOk: (handler: (payload?: unknown) => void) => DialogHandle;
  onDismiss: (handler: () => void) => DialogHandle;
  hide: () => void;
}

export interface OpenDialog {
  id: number;
  component: Component;
  props: Record<string, unknown>;
  persistent: boolean;
  noEscapeDismiss: boolean;
  maximized: boolean;
  width?: string;
  height?: string;
  okHandlers: ((payload?: unknown) => void)[];
  dismissHandlers: (() => void)[];
  // Set once the component reported OK, so closing afterwards is not also
  // counted as a dismissal.
  settled: boolean;
}

export const dialogIdKey: InjectionKey<number> = Symbol("qdt-dialog-id");

const dialogs = ref<OpenDialog[]>([]);
let nextId = 1;

export function openDialogs() {
  return dialogs;
}

export function openDialog(
  component: Component,
  options: DialogOptions = {},
): DialogHandle {
  const entry: OpenDialog = {
    id: nextId++,
    component: markRaw(component),
    props: options.componentProps ?? {},
    persistent: options.persistent ?? false,
    noEscapeDismiss: options.noEscapeDismiss ?? false,
    maximized: options.maximized ?? false,
    width: options.width,
    height: options.height,
    okHandlers: [],
    dismissHandlers: [],
    settled: false,
  };
  dialogs.value = [...dialogs.value, entry];
  const handle: DialogHandle = {
    onOk(handler) {
      entry.okHandlers.push(handler);
      return handle;
    },
    onDismiss(handler) {
      entry.dismissHandlers.push(handler);
      return handle;
    },
    hide() {
      dismissDialog(entry.id);
    },
  };
  return handle;
}

function find(id: number | null): OpenDialog | undefined {
  if (id === null) return undefined;
  return dialogs.value.find((entry) => entry.id === id);
}

function remove(id: number) {
  dialogs.value = dialogs.value.filter((entry) => entry.id !== id);
}

export function resolveDialog(id: number | null, payload?: unknown) {
  const entry = find(id);
  if (!entry) return;
  entry.settled = true;
  for (const handler of entry.okHandlers) handler(payload);
  remove(entry.id);
}

export function dismissDialog(id: number | null) {
  const entry = find(id);
  if (!entry) return;
  if (!entry.settled) {
    for (const handler of entry.dismissHandlers) handler();
  }
  remove(entry.id);
}

// Drop-in for useDialogPluginComponent inside a dialog component.
export function useDialogComponent() {
  const id = inject(dialogIdKey, null);
  // Kept only so templates that still bind ref="dialogRef" keep compiling; the
  // host owns visibility now, so nothing reads it.
  const dialogRef = ref<unknown>(null);
  return {
    dialogRef,
    onDialogHide: () => dismissDialog(id),
    onDialogOK: (payload?: unknown) => resolveDialog(id, payload),
    onDialogCancel: () => dismissDialog(id),
  };
}
