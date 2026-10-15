# Python-Restbestand — Live-Prüfung 05.10.2026

Aktueller Quellbestand und Zugangsstatus: [06.10.2026](PYTHON_REMAINDER_2026-10-06.md).

Fortsetzung: [Scheduler-Builds und Sicherheitskorrektur](GO_SCHEDULER_PREPARATION_2026-10-05.md).
Der spätere Umstellungsversuch wurde erneut durch SSH-Authentifizierung blockiert;
die unten dokumentierten Dienste wurden noch nicht abgeschaltet.

Server lesend geprüft; keine Dienste gestoppt, Timer aktiviert oder Nachrichten
versendet. SSH funktioniert wieder. Live-API SHA-256:
`d67c6c0209812cb08325dc12a8d41561203e6c993785a77f8b510e6cda52cca3`.

## Laufzeit auf dem Server

| Bestandteil | Nachgewiesener Stand | Nächster Schritt |
| --- | --- | --- |
| Django/uWSGI `rmm.service` | Aktiv, Arbeitsverzeichnis `/rmm/api/tacticalrmm` | Nach Scheduler-Übergabe und Prüfung interner Verbraucher abschalten |
| ASGI `daphne.service` (Beschreibung: uvicorn) | Aktiv, gleiches Arbeitsverzeichnis | Nach Verbraucherprüfung abschalten |
| `celery.service`, `celerybeat.service` | Beide aktiv | Warteschlangen prüfen/leeren und Zuständigkeit an Go übergeben |
| Öffentliche API/Agent-/WebSocket-Routen | Aktive nginx-Proxy-Ziele zeigen auf Go-Port 18083; außerdem Mesh/NATS-Ziele | Go bleibt zuständig; kein Python-Fallback neu erforderlich |
| Alter nginx-Upstream `tacticalrmm` | Unix-Socket noch deklariert; keine `uwsgi_pass`-Direktive in der geprüften Ausgabe | Ungenutzte Deklaration beim Abschluss entfernen |
| Go-Policy-Abgleich | Eigener Timer aktiv; letzter Lauf erfolgreich, Exitcode 0 | Bestehenden Timer beibehalten |
| Go-Backup | Schedule-/Retention-Timer vorhanden | Bestehende Zuständigkeit beibehalten |
| Allgemeiner Go-Scheduler | `/opt/rmm-go-trial/scheduled-jobs` vorhanden, aber ältere Job-Auswahl | Aktuellen Stand aus der Produktions-Stagingquelle bauen und prüfen |
| 15 vorbereitete native Ersatz-Timer | In der Live-Timerliste nicht vorhanden | Erst nach Dry-Runs und Übergabe aktivieren |

Die Python-Beat-Konfiguration auf dem Server enthält weiterhin Produzenten für
Matrix, QDT-Berichte, Windows-Updates, Agent-Updates, verwaiste Aufgaben,
Ausfälle/Entwarnung, Snooze, Wartung, Cache, Task-Synchronisation/-Ausführung,
SNMP-Aufbewahrung, Mesh und alte Berichte. Das Vorhandensein eines Eintrags
beweist nicht seine tatsächlichen Seiteneffekte: Featureflags, Queue-Zustand und
bereits abgeschaltete Teilaufgaben müssen vor der Übergabe separat geprüft werden.
Insbesondere ist Mesh laut bisherigem Übergabeprotokoll bereits Go zugeordnet.

## Noch Python-Code beziehungsweise fehlende Funktionsgleichheit

- **Altes Reporting:** Python besitzt das freie Rendering mit Jinja, ORM-Abfragen,
  Plotly/pandas und WeasyPrint. Die Produktions-Stagingquelle enthält native
  QDT-Berichte und einen begrenzten, geprüften PDF-Adapter. Freie Vorschau/
  Ausführung sowie Teile der alten Asset-Verwaltung liefern ausdrücklich 501.
  Die Vorlagen-/Zeitplanverwaltung ist dort bereits teilweise nativ; alte
  Dokumente, die sämtliche CRUD-Funktionen als fehlend aufführen, sind überholt.
- **SNMP-Poller auf Geräten:** Provisionierung liefert plattformspezifische
  Launcher, die `qdt-snmp-probe` im Agent-ProgramDir starten. API, Auswertung und
  Poller-Logik sind Go; das Binary muss pro Site ausgeliefert und der Poller
  repariert werden, bevor alte Python-Aufgaben entfallen.
- **Lokale Einrichtung:** Nach der Live-Prüfung wurde `docker/qdt-rmm/configure.py`
  durch `go run ./api/go/cmd/configure/main.go` ersetzt. Das Go-Kommando erzeugt
  neue Zugangsdaten atomar mit Modus 0600 und überschreibt keine bestehenden
  Dateien oder Symlinks. Dies ändert keine laufende Serverinstallation.
- **Lokales Datenbank-Upgrade:** Ebenfalls nach der Live-Prüfung auf
  `go run ./api/go/cmd/upgrade-database/main.go` umgestellt. Vorschau bleibt offline;
  `--apply` ist auf den lokalen Compose-Dienst `db` beschränkt. Der eigene
  Transaktionsrahmen von Migration 028 wird beim Bündeln entfernt, damit ein
  späterer Fehler auch diese Änderungen zurückrollt. Die eigenständige SQL-Datei
  bleibt unverändert. Go-Race-Tests und fünf isolierte PostgreSQL-16-Szenarien
  (Wiederholung/Rechte, Migrationsfehler, Rechtefehler, fehlende Basistabelle,
  Schemaabweichung) bestanden. Keine bestehende Anwendungsdatenbank aktualisiert.
- **Lokaler Agent-Build:** `build_agents.py` und dessen Python-Tests wurden durch
  `go run ./api/go/cmd/build-agents/main.go` und Go-Tests ersetzt. Sechs Zielvarianten,
  optionale Windows-Signierung, Passwortdatei und atomarer Austausch je Artefakt
  bleiben erhalten. Fehler bei Build, Signierung oder Prüfung erhalten die vorige
  Datei; keine automatische Verteilung an Geräte. Die Signierungsabläufe werden
  mit simulierten Werkzeugen geprüft, ohne Zugriff auf echte Zertifikate.
  Go-Race-Tests bestanden; der echte Agent-Quellbaum ließ sich für alle sechs Ziele
  in ein temporäres Verzeichnis kompilieren. ELF-/PE-/Mach-O-Architekturen geprüft.
  Bestehende Downloads und Produktionsserver wurden nicht verändert.
- **Lokaler Routing-Check:** Am 06.10.2026 wurde `check_routes.py` durch
  `go run ./api/go/cmd/check-routes/main.go` ersetzt. Tests und sechs Prüfungen
  am lokalen Proxy bestanden; kein Zugriff auf Produktionsgeräte.
- **Weitere lokale Werkzeuge:** Compose-Konfigurationstests und Vergleichstests unter
  `api/go/tools/` benötigen weiterhin Python. Diese Werkzeuge gehören nicht zum
  laufenden Go-Backend. Der alte Django-Quellbaum bleibt außerdem Referenz und
  Rückfalloption.
- **Benutzerskripte:** Die angebotene Skriptsprache Python bleibt unabhängig von
  der Backend-Migration ein möglicher Interpreterbedarf auf den Zielgeräten.

## Reihenfolge der Fortsetzung

1. Aktuelle Go-Jobs und PDF-Adapter aus
   `ignore/backup-production-20261003/api` bauen; Live-Schema und Rechte prüfen.
2. Jobs ohne Seiteneffekte probeweise ausführen und alle aktiven alten
   Berichtspläne mit dem nativen Adapter prüfen.
3. Python-Produzenten anhalten, tatsächliche Celery-/Broker-Restarbeit prüfen
   und erst danach die vorbereiteten Go-Timer übernehmen lassen. Bestehende
   Backup-, Policy-, Mesh- und Benachrichtigungsprozesse nicht doppelt starten.
4. Check-ins, Rückmeldungen und Job-Ergebnisse kontrollieren; anschließend
   ungenutzte Python-Webdienste deaktivieren, Installation für Rollback behalten.
5. Für vollständige Python-Freiheit auch auf Geräten und beim Betrieb: SNMP-Poller
   und lokale Hilfsprogramme separat migrieren. Fehlende alte Reporting-Funktionen
   explizit portieren oder ihre Verwendung auf native QDT-Berichte umstellen.

Vorbereitete Übergabe:
`output/qdt-rmm-go/deploy/NATIVE-SCHEDULER-HANDOVER.md` und
`output/qdt-rmm-go/deploy/native-schedules.sh`.
Die dortige Aussage über einen fehlerhaften Policy-Timer und fehlenden SSH-Zugang
ist durch diese Live-Prüfung überholt.
