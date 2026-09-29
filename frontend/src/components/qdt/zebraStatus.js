const STATES = {
  1: ["Bereit", "positive"], 2: ["Druckt", "positive"],
  3: ["Aufwärmen", "warning"], 4: ["Warnung", "warning"], 5: ["Fehler", "negative"],
};
const ERRORS = {
  media_low: "Etiketten / Papier knapp", media_out: "Etiketten / Papier leer",
  supply_low: "Verbrauchsmaterial knapp", supply_out: "Verbrauchsmaterial leer",
  cover_open: "Abdeckung offen", jammed: "Medienstau", offline: "Drucker offline",
  service: "Service erforderlich", input_missing: "Zufuhr fehlt", output_missing: "Ausgabe fehlt",
  supply_missing: "Verbrauchsmaterial fehlt", output_near_full: "Ausgabe fast voll",
  output_full: "Ausgabe voll", input_empty: "Zufuhr leer", maintenance: "Wartung fällig",
};
export function zebraStatusLabel(sample, readings, now = Date.now()) {
  const time = Date.parse(sample?.timestamp);
  if (!Number.isFinite(time) || now - time > 15 * 60000)
    return { label: "Status veraltet", color: "grey", detail: "Keine aktuelle Statusmeldung verfügbar." };
  const state = STATES[sample.value];
  if (!state) return { label: "Unbekannt", color: "grey", detail: "Der Drucker liefert keinen auswertbaren SNMP-Status." };
  const errors = readings.filter(r => r.value === 1 && Math.abs(Date.parse(r.timestamp) - time) < 5000 && r.metric.startsWith("printer.error."))
    .map(r => ERRORS[r.metric.slice("printer.error.".length)]).filter(Boolean);
  return { label: state[0], color: state[1], detail: [...new Set(errors)].join(" · ") || "Vom Drucker gemeldeter Zustand." };
}
