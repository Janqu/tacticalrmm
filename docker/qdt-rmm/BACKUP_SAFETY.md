# Backup-Prüfungen und Freigabe

Entwicklungsstand 04.10.2026: Ein Go-Wächter und automatische Leseprüfungen sind
implementiert und lokal getestet, aber wegen fehlendem SSH-Zugang **noch nicht
produktiv aktiviert**. Verhalten, Prüfungen und Rollout:
[Backup-Wächter](../../api/go/deploy/BACKUP_MONITOR_2026-10-04.md).
Die nachstehenden Betriebsgrenzen beschreiben weiterhin den bisherigen Live-Stand.

## Integrität prüfen

Unter **Backup Übersicht → Dateien / Restore → Vollständig prüfen** wird die
ausgewählte Primär- oder Zweitkopie vollständig über den Agenten gelesen.
Manifest, Verschlüsselungs-Tags, Block-Hashes, Dateigrößen und vorhandene
Blockgrößen-Indizes werden geprüft. Kein Restore-Verzeichnis wird angelegt.
Auch wiederverwendete Blöcke werden erneut vom gewählten Speicher gelesen.

Prüfungen sind separate Aufträge mit Status, Zeitpunkt und gelesenen Bytes.
Erfolg gilt nur für eine vollständig abgeschlossene Leseprüfung.
Ein Fehler oder Abbruch bleibt bestehen; verspätete Erfolgsmeldungen können ihn
nicht überschreiben. Pro Lauf, Ziel-Agent und Kopie ist höchstens eine Prüfung
aktiv. Die Ausführung endet nach spätestens 23 Stunden, vor Ablauf der
24-Stunden-Leseberechtigung. Nach einem Agent-Absturz bleibt der Auftrag aktiv,
bis er explizit abgebrochen wird; der alte Zeitstempel ist kein Erfolgsnachweis.
Die Übersicht zeigt den letzten Prüfstatus der Primärkopie des neuesten Laufs.

Die Prüfung benötigt Bandbreite in Größenordnung der gesamten Sicherung und
einen erreichbaren Agenten mit dem passenden Schlüssel. Ein bestandener Test
beweist Lesbarkeit, aber weder Anwendungsstart noch Vollständigkeit der
ursprünglich ausgewählten Quellen. Wiederholte Prüfung aktuell manuell;
kein automatischer Prüfzeitplan und kein automatischer SQL-/ZFS-/Image-Restore.

## Fehlende Läufe und Schlüssel

Die Übersicht meldet einen ausstehenden geplanten Start nach 15 Minuten.
Stündliche, tägliche, wöchentliche und monatliche Zeitpläne sowie deren Zeitzonen
werden berücksichtigt. Zeitpunkte vor der letzten Profiländerung werden nicht
rückwirkend beanstandet. Deaktivierte und manuelle Profile sind ausgenommen.
Dies überwacht geplante Starts, nicht die zugesicherte Dauer oder den Erfolg.
Hinweise werden beim Abruf der Übersicht berechnet; noch keine unabhängige
E-Mail-/Push-Alarmierung bei geschlossenem Dashboard.

Für die Auswertung je Kunde steht die Berichtsvorlage **Sicherungen**
(`template: backup`) bereit: Wiederherstellungspunkt und Alter je Profil,
Verstöße gegen das RPO-Ziel aus `rpo_hours` (Vorgabe 24 Stunden), verpasste
Zeitpläne, Fehlschläge der letzten sieben Tage, ungeprüfte Sicherungen und
Geräte ohne aktives Profil. Als Wiederherstellungspunkt gilt nur ein Lauf mit
Status Erfolg.

Ein hinterlegtes verschlüsseltes Recovery-Paket wird getrennt angezeigt.
Das Kennwort und eine Kopie des Pakets müssen außerhalb des RMM aufbewahrt
werden. ZFS-Raw-Streams benötigen zusätzlich die ursprünglichen ZFS-Schlüssel.

## Notfallschlüssel je Profil

Der Schlüsselbereich am Backup-Profil (Schlüsselsymbol in der Profilliste)
verwaltet die verschlüsselte Schlüsseldatei:

- **Einrichten**: Das Gerät hüllt seinen Backup-Schlüssel in ein Kennwort von
  mindestens 12 Bytes. Fehlt das Originalgerät, kann ein anderer Agent mit
  demselben Schlüssel die Datei erstellen.
- **Anzeigen**: Gibt die hinterlegte Datei zum Kopieren oder Speichern aus.
- **Kennwort ändern**: Hüllt denselben Schlüssel neu. Bereits ausgelagerte
  Kopien bleiben mit dem alten Kennwort gültig und müssen ersetzt werden.

Das Kennwort wird nicht gespeichert und kann nicht zurückgesetzt werden. Eine
neu erzeugte Datei wird nur bis zum Schließen des Fensters angezeigt. Profile
ohne Schlüsseldatei sind in der Liste mit **Kein Schlüssel** markiert: dort ist
nach einem Geräteverlust keine Wiederherstellung möglich.

## Wiederherstellung auf ein anderes Gerät

**Dateien / Restore** erlaubt neben dem Quellgerät jeden Agenten desselben
Kunden als Recovery-Agent. Suche, Vorschau und Wiederherstellung laufen dann
über dieses Gerät, das dafür den Backup-Schlüssel des Profils braucht:

- Quellgerät erreichbar: **Vom Quellgerät kopieren** überträgt den Schlüssel
  direkt von Agent zu Agent.
- Quellgerät verloren: **Notfalldatei importieren** mit dem Kennwort der
  Schlüsseldatei. Ohne Paket und Kennwort ist die Sicherung nicht lesbar; beides
  gehört außerhalb des RMM aufbewahrt.

Gestartete Wiederherstellungen stehen mit Status, Dateizahl, geschriebener Menge
und Zielordner im Dialog und können dort abgebrochen werden. Wiederhergestellt
wird immer in einen neuen Unterordner; bestehende Dateien werden nicht ersetzt.

## S3-Löschschutz

**Backup Speicher → Löschschutz-Konfiguration prüfen** liest die Object-Lock-
Standardeinstellung des gespeicherten Buckets. Keine Objekte werden geschrieben,
gelöscht oder gesperrt. Für benannte Ziele steht zusätzlich
GET /qdt_backup/storages/:id/protection/ bereit; die Rechteprüfung entspricht
der Speicherverwaltung.

Eine erkannte COMPLIANCE-/GOVERNANCE-Regel bestätigt ausschließlich den
Bucket-Standard. Sie beweist keinen Schutz vorhandener Objektversionen.
Fehlende Berechtigung, nicht unterstützte API und Netzwerkfehler gelten als
„nicht nachweisbar“. Governance kann mit entsprechender Berechtigung umgangen
werden. Auch geschützte Versionen können durch Löschmarker verdeckt werden.
Die Wiederherstellung solcher Versionen ist noch nicht in RMM automatisiert.
Darum noch keine Freigabe als ransomwarefeste alleinige Sicherung.

Vor Aktivierung auf einem echten Ziel: getrennten Speicherzugang und
Aufbewahrungsdauer festlegen; Upload-Kompatibilität, Bestandsschutz,
Metadaten-/Schlüsselsicherung und Wiederherstellung nach Löschmarkern praktisch
testen. Keine irreversible Bucket-Änderung wird durch die Prüfung vorgenommen.

Referenzen: [AWS GetObjectLockConfiguration](https://docs.aws.amazon.com/AmazonS3/latest/API/API_GetObjectLockConfiguration.html),
[AWS Object Lock / Löschmarker](https://docs.aws.amazon.com/AmazonS3/latest/userguide/object-lock.html).

## Rollout und praktische Abnahme

1. Bestehende Datenbank mit allen Backup-Migrationen bis 022 vorausgesetzt:
   Migration 026_backup_verification.sql in einer Transaktion vor dem neuen
   API-Start anwenden. Compose bindet sie für neue Datenbanken ein.
2. API und Oberfläche ausrollen, dann Agenten mit Fähigkeit backup_verify.
   Alte Agenten erhalten keinen Prüfauftrag; die API antwortet mit 409.
3. Testkopie sichern, vollständig prüfen und Dateien auf Ersatzgerät mit
   importiertem Recovery-Paket wiederherstellen.
4. Je echter Plattform getrennte Testziele bereitstellen: PostgreSQL/MariaDB/
   MSSQL mit Daten- und Anwendungsprüfung, Windows mit Systemstart,
   ZFS mit Receive und Prüfung der Eigenschaften/Daten. Umfang und Durchführung
   siehe [NATIVE_BACKUP.md](NATIVE_BACKUP.md).

Automatisierte Tests prüfen Korruption, fehlende Blöcke, Metadatenabweichungen,
Abbruch, Ersatz-Agent/Schlüsselimport mit Datei-Restore, Kundentrennung,
Statusübergänge, doppelte Prüfaufträge, Kalender/DST und S3-Fehlerzustände.
Das ersetzt keine Abnahme der konkreten produktiven Infrastruktur.
