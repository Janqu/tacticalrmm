import { ref } from "vue";

export type NotifyVariant =
  | "default"
  | "success"
  | "warning"
  | "destructive"
  | "info";

interface NotifyItem {
  id: number;
  message: string;
  variant: NotifyVariant;
  timeout: number;
}

const items = ref<NotifyItem[]>([]);
let nextId = 1;

function notify(
  message: string,
  options: { variant?: NotifyVariant; timeout?: number; type?: string } = {},
) {
  const variantMap: Record<string, NotifyVariant> = {
    positive: "success",
    negative: "destructive",
    warning: "warning",
    info: "info",
  };
  const variant =
    options.variant ??
    (options.type ? variantMap[options.type] ?? "default" : "default");
  const timeout = options.timeout ?? 2000;
  const id = nextId++;
  items.value = [...items.value, { id, message, variant, timeout }];
  if (timeout > 0) {
    setTimeout(() => dismiss(id), timeout);
  }
  return id;
}

function dismiss(id: number) {
  items.value = items.value.filter((n) => n.id !== id);
}

export function useNotify() {
  return { notify, dismiss, items };
}
