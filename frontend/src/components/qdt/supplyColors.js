// shared between the printer panel and the fleet overview, so a toner bar means
// the same colour everywhere

export const SUPPLY_COLORS = {
  black: "grey-9",
  cyan: "cyan",
  magenta: "pink",
  yellow: "amber",
};

export const METRIC_LABELS = {
  "pages.total": "Seiten gesamt",
  "uptime.seconds": "Laufzeit",
  "battery.charge_percent": "Ladung",
  "battery.minutes_remaining": "Restlaufzeit",
  "battery.status": "Batteriestatus",
  "output.load_percent": "Last",
  "interfaces.count": "Schnittstellen",
};

export function prettify(metric) {
  if (METRIC_LABELS[metric]) return METRIC_LABELS[metric];
  const rest = metric.split(".").slice(1).join(" ").replace(/_/g, " ");
  return rest.charAt(0).toUpperCase() + rest.slice(1);
}

export function levelColor(value) {
  if (value <= 10) return "negative";
  if (value <= 20) return "warning";
  return "positive";
}

export function supplyColor(metric, value) {
  // a low cartridge should read as low even when its own colour is cheerful
  if (value <= 20) return levelColor(value);
  const name = metric.slice("supply.".length);
  return SUPPLY_COLORS[name] ?? "primary";
}

/** newest reading per metric; `latest` is the payload of GET /qdt_snmp/latest/
 * for one device: {metric: {value, timestamp}} */
export function supplyEntries(latest) {
  return Object.entries(latest ?? {})
    .filter(([metric, r]) => metric.startsWith("supply.") && r.value !== null)
    .sort((a, b) => a[0].localeCompare(b[0]))
    .map(([metric, r]) => ({
      metric,
      label: prettify(metric),
      value: Math.round(r.value * 10) / 10,
      color: supplyColor(metric, r.value),
    }));
}

/** days until a supply runs out, from a least-squares trend over the readings;
 * null when the trend is not clearly falling */
export function forecastDays(readings, metric) {
  const points = readings
    .filter((r) => r.metric === metric && r.value !== null)
    .map((r) => [new Date(r.timestamp).getTime() / 86400000, r.value])
    .sort((a, b) => a[0] - b[0]);
  if (points.length < 5) return null;

  const n = points.length;
  const sx = points.reduce((s, p) => s + p[0], 0);
  const sy = points.reduce((s, p) => s + p[1], 0);
  const sxy = points.reduce((s, p) => s + p[0] * p[1], 0);
  const sxx = points.reduce((s, p) => s + p[0] * p[0], 0);
  const denom = n * sxx - sx * sx;
  if (!denom) return null;

  const slope = (n * sxy - sx * sy) / denom; // percent per day
  const current = points[points.length - 1][1];
  // less than a tenth of a percent a day is noise, not a trend
  if (slope >= -0.1 || current <= 0) return null;
  return Math.round(current / -slope);
}
