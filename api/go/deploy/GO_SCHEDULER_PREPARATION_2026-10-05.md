# Go-Scheduler: Vorbereitung und Update-Korrektur, 05.10.2026

Status: lokal umgesetzt und getestet; kein Deployment. Beide SSH-Versuche in
diesem Arbeitsgang wurden mit `Permission denied (publickey)` abgewiesen.
Die SSH-Konfiguration des Hosts verwendet den Keeper-SSH-Agent. Die zuvor
bestätigte Erreichbarkeit ist damit nicht mehr gegeben.
Beim erneuten Versuch wurde die lokale Ursache eingegrenzt: `ssh-add -l` mit
dem konfigurierten Keeper-Socket liefert `Error connecting to agent: Connection
refused`. Auch für `console.qdt.computer` ist derselbe Agent konfiguriert; eine
passende bestehende SSH-Masterverbindung wurde nicht gefunden.

## Änderung

Der automatische Agent-Update-Job der Produktions-Stagingquelle nutzte bislang
eigene Downloadnamen ohne Manifest-Prüfsumme und akzeptierte keine QDT-Revisionsnummern.
Er verwendet jetzt dieselbe HTTPS-Manifestprüfung, Versionsauswertung und
Paketnamensbildung wie der manuelle Update-Endpunkt. Windows-Installer werden
über ihren veröffentlichten Installer-Namen ausgewählt; rohe EXE-Dateien werden
nicht als Ersatz konstruiert.

Der Job lädt das Manifest einmal vor den Agent-Transaktionen. Auch ein Dry-Run
prüft das Manifest über einen HTTPS-GET, schreibt aber keine Aufträge und sendet
keine Agent-Befehle. Ein fehlendes oder ungültiges Manifest verhindert den Lauf;
eine fehlende Prüfsumme verhindert den Auftrag für das betroffene Gerät.
Auftrag und Agent-Nachricht enthalten die SHA-256-Prüfsumme. Bereits offene
Aufträge bleiben bei unbestätigter Zustellung erhalten und werden nicht erneut
gesendet. Aktuelle beziehungsweise neuere QDT-Builds werden übersprungen.

Geändert und synchronisiert:

- `output/qdt-rmm-go/internal/httpapi/periodic_agent_jobs.go` und zugehöriger Test.
- Dieselben Dateien in `ignore/backup-production-20261003/api/internal/httpapi/`.

Der eigenständige ältere Migrationszweig `api/go` besitzt eine andere
Scheduler-Implementierung und ist nicht die Quelle dieser Server-Binaries.
Auch diese Implementierung wurde inzwischen angeglichen: HTTPS-Manifest und
SHA-256 sind Pflicht, QDT-Versionen werden erkannt, Offline-Geräte übersprungen
und bestehende offene Update-Aufträge beibehalten. Vor einer neuen Reservierung
werden Version, Plattform, Architektur, Erreichbarkeit und offene Aufträge unter
derselben Agent-Zeilensperre wie bei manuellen Updates erneut geprüft.

Der produktionsnahe CLI-Jobrunner gibt außerdem seinen Ergebnisbericht auch
bei einem Fehler aus. Fehlgeschlagene oder unbestätigte Teilaufträge bei
Agent-Updates, Task-Ausführung/-Synchronisation, Backup-Starts, Report-Zustellung
und Inventar-Erinnerungen liefern jetzt einen Fehler-Exitcode. Damit erscheinen
solche Läufe nicht mehr als erfolgreiche systemd-Dienste. Gesperrte oder bewusst
übersprungene Kandidaten allein gelten weiterhin nicht als Fehler. Es wurde
kein automatischer Wiederholungsmechanismus hinzugefügt und es werden keine
rohen Datenbank-/Transportfehlermeldungen mit möglichen Geheimnissen ausgegeben.

Weitere Korrektur beim Fortsetzen: `resolve-pending-actions` verwendete für
QDT-Builds ausschließlich den PEP-440-Parser. Damit wurde schon die konfigurierte
Zielversion `2.11.1-qdt6` abgewiesen und abgeschlossene Updates konnten nicht
aufgelöst werden. Die gemeinsame Versionsnormalisierung dieses Jobs erkennt
jetzt QDT-Revisionsnummern; andere Builds bleiben verschieden und ungültige
Revisionen werden abgewiesen. Die Korrektur samt Regressionstest liegt in allen
drei Quellständen unter `internal/jobs/version.go` und `pending_test.go`.
Die bisherige PEP-440-Kompatibilität bleibt durch die bestehenden Tests geprüft.

## Prüfung und Artefakte

Erfolgreich in der Produktions-Stagingquelle mit isoliertem PostgreSQL:

```sh
rtk proxy env TRMM_REPORT_TEST_POSTGRES=1 TRMM_AVAILABILITY_DB_TEST=1 \
  go test -race ./internal/httpapi \
  -run 'TestPeriodic|TestManualAgentUpdate|TestAgentUpdateManifest|TestLegacyReport|TestCoreMaintenance|TestRefreshClientSiteChecks|TestAvailability' -count=1
```

Zusätzlich `go test ./deploy ./internal/jobs -count=1` im eigenständigen
Go-Repository: Zeitplan-Erzeugung, Schutz vor parallelem Celery-Betrieb,
Kalender und Job-Hilfsfunktionen erfolgreich. `git diff --check` ohne Befund.
Keine produktiven Nachrichten oder Gerätebefehle wurden für diese Tests gesendet.
Der neue Test `TestPendingQDTVersions` schlug vor der Korrektur reproduzierbar
fehl. Danach bestanden `go test -race ./internal/jobs ./internal/pep440 -count=1`
in der Produktions-Stagingquelle sowie dieselben Pakete ohne Race Detector im
ursprünglichen `api/go`-Zweig. Diese zusätzlichen Tests prüfen die Versionslogik;
ein produktiver Joblauf ist weiterhin nicht erfolgt.

Zusätzliche Prüfung nach der Angleichung des ursprünglichen Go-Zweigs:
`TRMM_SCHEDULED_JOBS_TEST_POSTGRES=1 go test -race ./internal/httpapi -run
'TestAutoUpdateAgentsPostgres|TestInstallScheduledWinUpdatesPostgres|TestManualAgentUpdate|TestAgentUpdateManifest'
-count=1` erfolgreich. Die beiden Scheduler-PostgreSQL-Tests verwenden vollständig
isolierte, nach Abschluss entfernte Schemas; der separat optierbare manuelle
Update-PostgreSQL-Test war in diesem Lauf nicht aktiviert.
`go test -race ./cmd/scheduled-jobs ./internal/jobs -count=1` in der
Produktions-Stagingquelle ebenfalls erfolgreich, einschließlich der Prüfung von
Teilfehlern, unbestätigten Ergebnissen, Ausgabeproblemen und Fehlerredaktion.

Linux/amd64-Builds mit `CGO_ENABLED=0` erfolgreich:

`ignore/go-retirement-20261005/` enthält `scheduled-jobs`, `legacy-reports`,
`native-schedules.sh`, den vollständigen verwendeten Go-Quellstand in
`source.tar.gz` und `SHA256SUMS`.

Der Installer wurde anschließend ebenfalls abgesichert und im Paket aktualisiert:
Alle 17 Unit-Dateien werden vorab erzeugt, alle Zielpfade auf Konflikte geprüft
und mit `systemd-analyze verify` validiert. Erst danach werden sie ohne
Überschreiben veröffentlicht. Bei behandelbaren Fehlern entfernt der Installer
nur seine eigenen Dateien. Er startet und aktiviert weiterhin keine Timer.
Die Dienst-Startprüfung verlangt zwei erfolgreiche Abfragen mit Zustand
`inactive`; unbekannte oder noch nicht vollständig gestoppte Python-Dienste
geben keinen Go-Start frei. `go test ./deploy -count=1` und Shell-Syntaxprüfung
bestanden. Die lokalen Tests ersetzen systemd durch inaktive Testprogramme;
eine echte systemd-Prüfung auf dem Server und die Aktivierung bleiben offen.

## Offener produktiver Schritt

Nach Wiederherstellung des SSH-Zugangs: aktuellen API-Hash und Dienstzustände
erneut prüfen, Rollback-Dateien/DB-Sicherung anlegen, effektive Job-Konfiguration
übernehmen, alle produktiven Dry-Runs und PDF-Vorschauen prüfen. Anschließend
Celery-Produzenten und Warteschlangen kontrolliert übergeben und die geprüften
nativen Timer aktivieren. Bestehende Backup-/Policy-/Mesh-Zuständigkeit bleibt
beim jeweiligen Go-Prozess. Der konkrete Ablauf steht in
[NATIVE-SCHEDULER-HANDOVER.md](NATIVE-SCHEDULER-HANDOVER.md) und
`native-schedules.sh` in diesem Verzeichnis (an aktuelle Jobnamen angepasst).
