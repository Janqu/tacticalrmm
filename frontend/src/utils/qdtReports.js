export const reportTemplates = [
  {
    value: "health",
    label: "Kundenübersicht",
    icon: "assessment",
    description: "Zustand der IT und konkreter Handlungsbedarf.",
    sections: ["summary", "recommendations", "agents", "alerts"],
  },
  {
    value: "inventory",
    label: "Inventar",
    icon: "devices",
    description:
      "Rechnernamen, IPs, Domäne, RAM, CPU und Festplatten im Detail.",
    sections: ["summary", "agents"],
  },
  {
    value: "printers",
    label: "Druckerbericht",
    icon: "print",
    description:
      "SNMP-Drucker mit Füllständen, Druckvolumen und Verschleißwerten.",
    sections: ["summary", "recommendations", "agents"],
  },
  {
    value: "patches",
    label: "Patchstatus",
    icon: "system_update",
    description: "Freigegebene Updates, fehlende Patches und Neustarts.",
    sections: ["summary", "recommendations", "agents"],
  },
  {
    value: "issues",
    label: "Störungen",
    icon: "warning_amber",
    description:
      "Nicht erreichbare Geräte, fehlgeschlagene Checks und offene Alarme.",
    sections: ["summary", "recommendations", "agents", "alerts"],
  },
  {
    value: "software",
    label: "Softwareinventar",
    icon: "apps",
    description: "Installierte Programme mit Version, Hersteller und Gerät.",
    sections: ["summary", "agents"],
  },
  {
    value: "low_ram",
    label: "Wenig RAM",
    icon: "memory",
    description: "Geräte mit installierter RAM-Kapazität unter dem Grenzwert.",
    sections: ["summary", "recommendations", "agents"],
  },
  {
    value: "low_disk",
    label: "Wenig Speicherplatz",
    icon: "storage",
    description: "Laufwerke mit wenig freiem Speicher priorisieren.",
    sections: ["summary", "recommendations", "agents"],
  },
  {
    value: "reboots",
    label: "Neustarts ausstehend",
    icon: "restart_alt",
    description: "Geräte mit gemeldetem Neustartbedarf.",
    sections: ["summary", "recommendations", "agents"],
  },
  {
    value: "backup",
    label: "Sicherungen",
    icon: "backup",
    description:
      "Wiederherstellungspunkte, RPO-Verstöße und Geräte ohne Backup-Profil.",
    sections: ["summary", "recommendations", "agents"],
  },
  {
    value: "offline",
    label: "Nicht erreichbar",
    icon: "cloud_off",
    description: "Offline- und überfällige Geräte mit letztem Kontakt.",
    sections: ["summary", "recommendations", "agents"],
  },
];

// Which extra filters the API evaluates per template. Sending the others would
// only pad the query string and the saved configuration.
export const templateFilters = {
  backup: ["rpo_hours"],
  low_ram: ["ram_below_gb"],
  low_disk: ["disk_free_below_percent"],
  software: ["software_query"],
  inventory: ["ram_below_gb", "disk_free_below_percent"],
};

// Templates that do not look back over installed patches.
const withoutPatchWindow = ["reboots", "offline", "backup", "printers"];

const filterBounds = {
  rpo_hours: { min: 1, max: 8760, fallback: 24 },
  ram_below_gb: { min: 1, max: 4096, fallback: 8 },
  disk_free_below_percent: { min: 1, max: 100, fallback: 10 },
  patch_days: { min: 1, max: 365, fallback: 30 },
};

function boundedFilter(name, value) {
  const bounds = filterBounds[name];
  const number = Math.trunc(Number(value));
  if (!Number.isFinite(number)) return bounds.fallback;
  return Math.min(bounds.max, Math.max(bounds.min, number));
}

// Clamped here as well as server side: an out-of-range value would come back as
// a validation error instead of a report.
export function reportQueryParams(template, filters = {}) {
  const params = {
    template,
    monitoring_type: ["all", "server", "workstation"].includes(filters.monitoring_type)
      ? filters.monitoring_type
      : "all",
  };
  if (filters.site_id) params.site_id = filters.site_id;
  if (!withoutPatchWindow.includes(template)) {
    params.patch_days = boundedFilter("patch_days", filters.patch_days);
  }
  for (const name of templateFilters[template] ?? []) {
    if (name === "software_query") {
      const query = String(filters.software_query ?? "").trim().slice(0, 120);
      if (query) params.software_query = query;
      continue;
    }
    params[name] = boundedFilter(name, filters[name]);
  }
  return params;
}

export function reportAgents(report, template) {
  if (!report) return [];
  return template === "issues"
    ? report.agents.filter(
        (agent) =>
          ["offline", "overdue"].includes(agent.status) ||
          agent.checks.failing > 0 ||
          agent.open_alerts > 0,
      )
    : report.agents;
}

export function recommendations(report) {
  if (!report) return [];
  const s = report.summary;
  return [
    {
      count: s.overdue,
      title: "Überfällige Geräte prüfen",
      text: "Verbindung und Agent-Dienst prüfen; ausgefallene Systeme priorisieren.",
      severity: "negative",
    },
    {
      count: s.checks_failing,
      title: "Fehlgeschlagene Checks untersuchen",
      text: "Prüfergebnisse am jeweiligen Gerät öffnen und Ursache beheben.",
      severity: "negative",
    },
    {
      count: s.open_alerts,
      title: "Offene Alarme bearbeiten",
      text: "Meldungen bewerten, Ursache beheben und anschließend bestätigen.",
      severity: "warning",
    },
    {
      count: s.patches_pending,
      title: "Freigegebene Patches installieren",
      text: "Installation im nächsten Wartungsfenster einplanen.",
      severity: "warning",
    },
    {
      count: s.patches_missing,
      title: "Fehlende Patches bewerten",
      text: "Noch nicht freigegebene Updates und geerbte Freigaben prüfen.",
      severity: "warning",
    },
    {
      count: s.needs_reboot,
      title: "Neustarts einplanen",
      text: "Ausstehende Neustarts mit den Anwendern abstimmen.",
      severity: "warning",
    },
    {
      count: s.offline,
      title: "Offline-Geräte prüfen",
      text: "Geplante Abschaltungen von unerwarteter Nichterreichbarkeit unterscheiden.",
      severity: "warning",
    },
  ].filter((item) => item.count > 0);
}

export function csvContent(headers, rows) {
  const cell = (value) => {
    let text = String(value ?? "");
    // Neutralize spreadsheet formulas, including leading whitespace/control characters.
    if (/^[\s\u0000-\u001f]*[=+@-]/.test(text) || /^[\t\r\n]/.test(text))
      text = "'" + text;
    return '"' + text.replaceAll('"', '""') + '"';
  };
  return (
    "\ufeff" +
    [headers, ...rows].map((row) => row.map(cell).join(";")).join("\r\n")
  );
}
