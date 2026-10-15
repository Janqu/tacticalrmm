# Backup-Release — 2026-10-03

Live auf https://rmm.q-dt.de, serverseitig verifiziert um 13:03 UTC.
Echte PostgreSQL-/Datei-Abnahme abgeschlossen um 13:24:53 UTC.

## Veröffentlichung

- Isolierte Quelle: `ignore/backup-production-20261003/api` und `web`.
  Grundlage ist die tatsächlich laufende MDM-Setup-/Polish-Version; darauf wurden
  die Backup-Dateien aus `output/qdt-rmm-go` und gezielte UI-Erweiterungen übertragen.
  Bestehende Speicherverwaltung, Zweitkopien, Recovery-Agent-Auswahl,
  Schlüsselverwaltung und Profilassistent wurden erhalten. Kein pauschales
  Überschreiben mit dem abweichenden lokalen Frontend.
- API SHA256: `06919bcbd903a43dd23fb0a295df7a0ffd003d546725c239aa9bf4eeb6bad5f6`.
- Backup-Scheduler SHA256: `362bc9ec7c6cc764da447b25bb254695ee07cf1def7110c8ca57940be8510615`.
- Frontend: `/var/www/rmm/releases/qdt-web-backup-20261003`.
  Index SHA256: `8dbb5eb24a5d79f325ffa26697afae653f5692fcc2329780be1679255be5b30f`.
- Migration 026 in einer Transaktion mit begrenzter Sperrwartezeit eingespielt.
  Vorheriger vollständiger DB-Dump wurde mit `pg_restore --list` geprüft.
- Bedienung: **Werkzeuge → Backup Übersicht**; grün/gelb/rot für Erfolg/Warnung/
  Fehler, blau für laufend/wartend, grau ohne Lauf. Integritätsprüfung über
  **Dateien / Restore** bzw. den bisherigen Restore-Browser.
- MDM-Optionen, Geräte, Android-Setup, Gerätezugriff und Backup-Leseendpunkte:
  neun authentifizierte Antworten und neun anonyme Ablehnungen erfolgreich.
  Öffentlicher HTML-Inhalt stimmt mit dem Build überein. Live-Browserprüfung
  bestätigt geladene Übersicht und bestehende Kundenläufe.

## Pilot und Wiederherstellung

Nur RMM-eigener Linux-Agent 470 (`rmm`) auf `2.11.1-qdt8` aktualisiert.
SHA256: `0bcfa974a722465adabf21de4ae090a01ea7a1fa6f7ddef36156556764d5f78a`.
Ein entdeckter Unix-Pfadfehler wurde im gemeinsamen Agent-Konstruktor korrigiert:
ProgramDir ist jetzt `/opt/tacticalagent`. Regressionstest vorhanden; Änderung
mit Vorher-Prüfsumme in das kanonische `rmmagent`-Repository übernommen.

Es wurden ausschließlich neu angelegte Testdaten verwendet:

- PostgreSQL `qdt_backup_pilot_20261003`: 100 Datensätze einschließlich Umlauten.
- Kleine Testdatei unter `/root/qdt-backup-pilot-20261003/files`.
- Recovery-Paket über die geprüfte Agent-TLS-Verbindung eingerichtet; Kennwort
  und Paket liegen nur im root-geschützten Nachweisverzeichnis.
- Testprofil 9, Sicherungslauf 16: erfolgreich.
- Integritätsprüfung 5: erfolgreich, 2 Dateien / 3861 Bytes vollständig gelesen.
- Restore 6 scheiterte am noch fehlenden Zielordner; dies bleibt im Verlauf sichtbar.
- Nach Anlegen des getrennten Zielordners Restore 7: erfolgreich.
- Wiederhergestellte Datei bytegleich; `pg_restore --exit-on-error` in separate
  Datenbank `qdt_backup_restore_20261003` erfolgreich. Vergleich aller 100 Zeilen:
  `100:e0e8f0507cdbcc0cb07ab4fa51f86463`.
- Testprofil anschließend archiviert und deaktiviert. Die beiden vorhandenen
  Kundenprofile und deren Zeitpläne wurden nicht verändert; weiterhin 602 Agenten.

Backup-/MDM-API-Tests einschließlich PostgreSQL-Integration, Agent-Backup-Tests,
Unix-Pfadregression und Frontend-Build bestanden. Ein zusätzlich breit gewählter
Agent-Testlauf war nicht vollständig erfolgreich; er ist kein Teil des
bestandenen Backup-/MDM-Testnachweises. Produktionsabnahme wie oben separat erfolgt.
Lokale PostgreSQL-Testinstanz nach den Tests wieder gestoppt.

## Rückrollweg und offene Abnahmen

Serververzeichnis: `/root/qdt-backup-release-20261003` mit alten Binaries,
nginx-Konfiguration, DB-Dump, Release-Prüfsummen und Prüfnachweisen.
`rollback` stellt API/Scheduler/Frontend zurück, `rollback-agent` den Pilotagenten.
Additive Migration bleibt bestehen; keine DB-Rücksicherung über spätere Schreibvorgänge.
Beide automatischen Rückroll-Timer nach erfolgreicher Prüfung gestoppt.

Native PostgreSQL-Sicherung, vollständige Leseprüfung und Datei-/SQL-Restore sind
praktisch belegt. MariaDB/MySQL, MSSQL, Windows-Image-Systemstart und ZFS-Receive
sind noch nicht an echten Zielsystemen abgenommen. Eine Nachfrage zu separater
Test-VM bzw. Test-ZFS-Pool ist noch unbeantwortet. Kein flächiger Kundenagent-Rollout.
Kundenspezifische Datenbank-Zugänge und Image-Staging-Ziele müssen pro Gerät
eingerichtet werden; siehe `docker/qdt-rmm/NATIVE_BACKUP.md`.

Die vorhandenen Kundenprofile zeigen noch kein hinterlegtes Recovery-Paket.
Ein alter manueller Auftrag für mail-praxis-falk steht seit 2026-09-28 auf queued;
dieser wurde nicht stillschweigend als erfolgreich oder abgeschlossen markiert.
Freier Serverspeicher nach Release etwa 5,8 GB: kein Platz für Image-Staging.
Hardware-Checks und der vollständige Python-Scheduler-Ausstieg sind nicht Teil
dieses isolierten Backup-Releases. Bestehender MDM-Stand blieb erhalten.
