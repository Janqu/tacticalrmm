export const hardwareKinds = [
  { value: "smart", label: "SMART / NVMe", hint: "Datenträgerzustand, defekte Sektoren, NVMe-Warnbits und SSD-Verschleiß. Benötigt smartctl; keine Selbsttests werden gestartet." },
  { value: "temperature", label: "Temperaturen", warning: 80, critical: 95, unit: "°C", hint: "Alle vom Betriebssystem erreichbaren Temperatursensoren. Grenzwerte passend zur Hardware wählen." },
  { value: "memory", label: "Arbeitsspeicher", warning: 85, critical: 95, unit: "%", hint: "Belegung anhand des noch verfügbaren Arbeitsspeichers." },
  { value: "filesystem", label: "Dateisystem-Belegung", warning: 85, critical: 95, unit: "%", hint: "Prüft die eingebundenen lokalen Dateisysteme; zeigt den freien Speicher je Mountpoint." },
  { value: "inodes", label: "Inode-Belegung", warning: 85, critical: 95, unit: "%", hint: "Erkennt Dateisysteme, auf denen trotz freier Bytes keine neuen Dateien mehr angelegt werden können." },
  { value: "zfs", label: "ZFS-Pools", hint: "Poolzustand und Kapazität: Warnung ab 80 %, Fehler ab 95 %. Benötigt zpool." },
  { value: "raid", label: "Linux Software-RAID", hint: "Fehlende Mitglieder, inaktive Arrays und laufende Wiederherstellung aus Linux-sysfs. Keine Hardware-RAID-Controller." },
  { value: "ecc", label: "ECC-Speicherfehler", hint: "Linux-EDAC-Zähler seit dem Systemstart: korrigierte Fehler als Warnung, nicht korrigierbare Fehler kritisch." },
];

export function hardwareDefaults(kind) {
  const item = hardwareKinds.find((entry) => entry.value === kind);
  return { kind, warning: item?.warning || 0, critical: item?.critical || 0, hysteresis: item?.unit ? 3 : 0, recovery_samples: 2 };
}

export function hardwareCheckStatus(check, now = Date.now()) {
  const result = check.check_result || {};
  const last = Date.parse(result.last_run);
  if (!Number.isFinite(last)) return { tone: "warning", label: "Noch nicht geprüft", summary: "Ein Agent mit Hardware-Prüfungen muss installiert sein." };
  if (last > now + 300000 || now - last > (Math.max(60, Number(check.run_interval) || 120) * 2 + 120) * 1000) {
    return { tone: "warning", label: "Messung überfällig", summary: "Die letzte Messung ist nicht mehr aktuell. Agent und Prüfintervall kontrollieren." };
  }
  const state = result.extra_details?.hardware?.state;
  const label = { ok: "Gesund", warning: "Warnung", error: "Fehler", unknown: "Nicht prüfbar", recovering: "Entwarnung ausstehend" }[state] || "Nicht prüfbar";
  return { label, tone: state === "ok" && result.status === "passing" ? "positive" : result.alert_severity === "error" ? "negative" : "warning", summary: result.more_info || "Keine gültigen Hardware-Messwerte." };
}
