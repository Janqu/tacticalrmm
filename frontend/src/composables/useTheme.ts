import { ref, watch, computed } from "vue";
import { Dark } from "quasar";
import { useStorage } from "@vueuse/core";

const THEME_KEY = "qdt-theme";

const theme = useStorage<"light" | "dark" | "system">(THEME_KEY, "system");
const systemPrefersDark =
  typeof window !== "undefined" &&
  window.matchMedia("(prefers-color-scheme: dark)").matches;

const resolved = ref<"light" | "dark">(
  theme.value === "system" ? (systemPrefersDark ? "dark" : "light") : theme.value,
);

function apply(value: "light" | "dark") {
  if (typeof document === "undefined") return;
  document.documentElement.classList.toggle("dark", value === "dark");
  Dark.set(value === "dark");
  resolved.value = value;
}

if (typeof window !== "undefined") {
  apply(resolved.value);
  window
    .matchMedia("(prefers-color-scheme: dark)")
    .addEventListener("change", (e) => {
      if (theme.value === "system") apply(e.matches ? "dark" : "light");
    });
}

watch(theme, (v) => {
  if (v === "system") {
    const prefersDark = window.matchMedia("(prefers-color-scheme: dark)").matches;
    apply(prefersDark ? "dark" : "light");
  } else {
    apply(v);
  }
});

export function useTheme() {
  return {
    theme: computed(() => theme.value),
    resolved: computed(() => resolved.value),
    isDark: computed(() => resolved.value === "dark"),
    setTheme(value: "light" | "dark" | "system") {
      theme.value = value;
    },
    toggle() {
      theme.value = resolved.value === "dark" ? "light" : "dark";
    },
  };
}