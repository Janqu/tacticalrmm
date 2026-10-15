export const backupStates = {
  success: { label: "Erfolgreich", color: "#16a34a" },
  warning: { label: "Warnung", color: "#eab308" },
  failed: { label: "Fehler", color: "#ef4444" },
  active: { label: "Läuft / wartet", color: "#0ea5e9" },
  empty: { label: "Kein Lauf", color: "#94a3b8" },
};

export function backupDayState(day = {}) {
  return ["failed", "warning", "active", "success"].find((state) => day[state] > 0) || "empty";
}

export function backupDayLabel(day = {}) {
  const parts = ["success", "warning", "failed", "active"].filter((state) => day[state] > 0)
    .map((state) => `${day[state]} ${backupStates[state].label}`);
  return parts.join(" · ") || "Kein Lauf aufgezeichnet";
}

export function backupRunHealth(run) {
  if (run.status === "failed") return "failed";
  if (["queued", "running"].includes(run.status)) return "active";
  if (run.status !== "success") return "warning";
  return run.error || run.replica_error || run.replica_status === "failed" ||
    run.hook_results?.some((hook) => hook.status === "failed") || /^\d+ Pfade übersprungen/.test(run.log_tail || "") ? "warning" : "success";
}
