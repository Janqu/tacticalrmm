# Backup-Wächter und automatische Integritätsprüfung

Status: implementiert, lokal geprüft und als Linux-Release gebaut. **Noch nicht
produktiv ausgerollt.** SSH zum Produktionsserver meldet derzeit
`Permission denied (publickey)`. Keine Matrix-Nachricht und kein produktiver
Prüf-/Restore-Auftrag wurde in diesem Ausbau ausgelöst.

## Verhalten

`cmd/backup-monitor` läuft als Go-Einmalprozess über einen systemd-Timer alle
fünf Minuten. Die API verarbeitet weiterhin die vorhandene Matrix-Outbox.
Der Wächter arbeitet auch ohne geöffnetes Dashboard, aber nicht unabhängig
vom RMM-Server oder seiner Datenbank. Ein externer Ausfallwächter bleibt nötig.

- Fehlender geplanter Start: bestehende Kalenderlogik einschließlich Zeitzonen
  und Sommerzeit, 15 Minuten Toleranz. Manuelle und deaktivierte Zeitpläne
  werden nicht als fehlende Starts gemeldet.
- Startwarteschlange länger als 30 Minuten, Laufzeit über `--max-run` (Standard
  24 Stunden), fehlgeschlagener/abgebrochener letzter abgeschlossener Lauf,
  Warnungen oder erfolglose letzte Integritätsprüfung: Dashboard-Alarm und
  Nachricht an die bereits zugewiesenen Matrix-Kanäle.
- Alter erfolgreicher Backups: aus dem Zeitplan abgeleitete Fälligkeit plus
  erlaubte Laufzeit und 15 Minuten Toleranz, kein pauschales Tageslimit für
  Wochen-/Monatspläne.
- Eine offene Störung je Profil; dieselbe Schwere wird über die bestehende
  Matrix-Deduplizierung nicht bei jedem Sweep erneut versendet. Eskalation
  von Warnung zu Fehler erhält eine eigene Nachricht. Neue Störungen nach
  Entwarnung erhalten eine neue Alarm-ID. Manuelles Erledigen behebt den
  Befund nicht: der nächste Sweep kann einen neuen Alarm erzeugen.
- Entwarnung erst ohne verbleibenden Befund und nach erfolgreichem Backup oder
  erfolgreicher Prüfung seit Beginn der Störung. Ein bloßer Start reicht nicht.
- Wartungsmodus und Snooze werden berücksichtigt. Deaktivieren/Archivieren
  eines Profils erzeugt keine Erfolgsmeldung. Kundenbindung bleibt in einer
  eigenen Kontexttabelle erhalten, auch nach Profilentfernung oder Änderung
  des Alarmtyps; Gerätewechsel darf keine alten Meldungen fremden Kunden zeigen.
- Matrix verwendet unverändert die bestehenden Schwerefilter, Zielzuordnungen,
  Wiederholungsversuche und Zustellfristen. Ohne passenden Kanal keine
  Matrix-Nachricht. Kein neuer globaler Fallback-Kanal und keine Änderung
  bestehender Kunden-/Kanalzuordnungen.

Mit `--verify` liest der Agent die vollständige neueste erfolgreiche Sicherung
eines aktiven Profils. Haupt- und vorhandene erfolgreiche Zweitkopie haben
jeweils ein eigenes Intervall, standardmäßig 168 Stunden. Fehlgeschlagene oder
unklare Versuche erhalten mindestens 24 Stunden Abstand. Standardmäßig nur
ein neuer Auftrag je Aufruf; automatische Aufträge werden pro Gerät serialisiert.
Bereits laufende Backups, Restores oder Prüfungen verhindern einen neuen
automatischen Prüfstart. Manuell oder später gestartete Jobs können weiterhin
parallel laufen; es handelt sich nicht um eine globale Agent-Sperre.

Agent muss erreichbar sein und `backup_verify` sowie `restore_v2` melden.
Unklarer NATS-Versand lässt den Auftrag aktiv und wird nicht blind wiederholt.
Nach 24 Stunden werden nicht abgeschlossene Prüfaufträge als fehlgeschlagen
markiert. Späte Erfolgscallbacks können terminale Fehler nicht überschreiben.
Die Agenten begrenzen die Leseprüfung bereits auf 23 Stunden. Backupläufe
selbst werden vom Wächter lediglich gemeldet, nicht abgebrochen oder gelöscht.

Ein Prüfintervall ist keine Prüfung jedes einzelnen Backups. Es liest regelmäßig
eine vollständige neueste Kopie. Das verbraucht entsprechende Download-Bandbreite.
Eine bestandene Leseprüfung ersetzt keinen Datenbank- oder Systemstarttest.

## Validierung

- PostgreSQL-Regressionen für fehlende Starts, Überalterung, Laufzeiten,
  Alarm-Deduplizierung, Entwarnung, Wartungsmodus, Kundenwechsel, Timeout,
  Dry-Run, unklare Zustellung und Prüfung von Haupt-/Zweitkopie.
- Bestehende Backup-, Kalender-, Übersichts- und Matrix-Regressionstests im
  exakten Produktionsquellstand bestanden.
- Agent-Test `TestBackupVerifySnapshot`: verschlüsselte Testdaten gelesen,
  Recovery-Paket auf frischer Agent-Instanz importiert und Datei bytegenau
  wiederhergestellt. Korruption, fehlende Blöcke, falsche Metadaten und Abbruch
  werden abgewiesen. Weitere Replica-/Native-Tests bestanden.
- Keine Behauptung eines produktiven S3-, Datenbank-, Windows- oder ZFS-Restores.

## Ausrollen nach Wiederherstellung des SSH-Zugangs

Release: `ignore/backup-monitor-20261004/release.tar.gz`.
Quellstand: `ignore/backup-production-20261003/api`; Änderungen auch im Root-
Backend und `output/qdt-rmm-go`. Frontend/Login und Agent-Binaries unverändert.

1. Live-Binary gegen den erwarteten SHA-256 aus `deploy.sh` prüfen. Bei
   Abweichung zuerst den neuen Live-Quellstand abgleichen, nicht den Guard entfernen.
2. Datenbank sichern, additive Migration `029_backup_monitor.sql` anwenden,
   Go-API und Wächter installieren. `deploy.sh` enthält Rückfalltimer,
   API-Smoke-Test und Dry-Run unter dem echten Dienstkonto.
3. `preview.json`, aktive Profile und ihre effektiven Matrix-Zuordnungen prüfen.
   Datenbankrolle benötigt Zugriff auf die neue Kontexttabelle. Keine
   Zuordnung zu einem beliebigen vorhandenen Kanal ergänzen.
4. Einen kleinen echten Datei-Restore testen: eigene nicht vertrauliche Testdatei,
   separates Testprofil, Backup, vollständige Prüfung, Restore in einen neuen
   leeren Zielordner, SHA-256-Vergleich. Keine Produktivdatei überschreiben.
   Testläufe und Ergebnis protokollieren; ein tatsächlicher Ersatzgeräte-Test
   benötigt gesicherte Recovery-Schlüssel.
5. `systemctl enable --now qdt-backup-monitor.timer`; ersten Lauf, nächste
   Ausführung, Dashboard-Alarm und Matrix-Outbox kontrollieren. Keine künstlichen
   Fehler in Kundenbackups herstellen. Ergebnis und reale Zustellung nachtragen.

Der Installer lässt den Timer bis zu dieser Betriebsprüfung gestoppt. Der
Testdaten-Restore ist vorbereitet als Vorgehen, noch nicht ausgeführt.
Recovery-Pakete, Object Lock, PITR, inkrementelles ZFS und echte System-Restores
bleiben gesonderte Ausbauschritte; sie sind durch diesen Wächter nicht erledigt.
