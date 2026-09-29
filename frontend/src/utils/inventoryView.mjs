export const technicalLabels = {
  source: "Quelle",
  name: "Gemeldeter Name",
  model: "Modell",
  serial: "Seriennummer",
  os: "Betriebssystem",
  ram_gb: "RAM (GB)",
  public_ip: "Öffentliche IP",
  ip: "IP-Adresse",
  status: "Erreichbarkeit",
  last_seen: "Letzter Kontakt",
};
export function displayValue(value) {
  if (value == null || value === "") return "Unbekannt";
  if (typeof value === "boolean") return value ? "Ja" : "Nein";
  if (Array.isArray(value))
    return value.map(displayValue).join("; ") || "Unbekannt";
  if (typeof value === "object") return JSON.stringify(value);
  return String(value);
}
export function technicalGroups(detected = {}) {
  const groups = new Map();
  for (const [key, raw] of Object.entries(detected)) {
    if (key === "Datenstand") continue;
    const split = key.indexOf(" · ");
    const name = split < 0 ? "Verbindung & Identität" : key.slice(0, split);
    const label =
      split < 0 ? technicalLabels[key] || key : key.slice(split + 3);
    const category = /^(Netzwerk|Switch|Interface|PoE)/.test(name)
      ? "Netzwerk"
      : /^(Laufwerk|Datenträger)/.test(name)
        ? "Speicher"
        : /^(Hardware|Prozessor|RAM|BIOS|Mainboard|Grafik)/.test(name)
          ? "Hardware"
          : /^(System|Betriebssystem|Verbindung)/.test(name)
            ? "System"
            : "Weitere";
    if (!groups.has(name)) groups.set(name, { name, category, rows: [] });
    groups.get(name).rows.push({ label, value: displayValue(raw) });
  }
  return [...groups.values()];
}
