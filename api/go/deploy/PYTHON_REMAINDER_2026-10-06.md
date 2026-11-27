# Verbleibendes Python — 06.10.2026

Überholt für den Produktionsbetrieb: [Abschluss und Live-Nachweise vom
28.10.2026](PYTHON_RETIREMENT_2026-10-28.md). Die folgenden Angaben sind historisch.

## Fortschreibung 14.10.2026

Der lokale Pflichtpfad ist Python-frei: GitHub-CI, Release-Images, Compose-Test,
Einrichtung, Datenbank-Upgrade, Agent-Build, API und Scheduler verwenden Go.
Der vollständige Go-Race-Testlauf bestand, das Frontend baute erfolgreich und
das gebaute API-Image enthält weder `python` noch `python3`. Der Release-Workflow
baut nur noch das Go-API- und das Web-Image. Nicht mehr verwendete Python-Helfer
für das aufgegebene Mixed-Runtime-Staging wurden entfernt.

Die Python-Dateien unter `api/go/tools/` bleiben ausschließlich als historische,
optionale Differenznachweise erhalten; kein Build, Test-Gate oder Runtime-Paket
ruft sie auf. Frei gewählte Python-Skripte auf verwalteten Endgeräten bleiben
eine Benutzerfunktion und sind keine Backend-Abhängigkeit.

Der Produktionsabschluss ist weiterhin blockiert. Eine lesende SSH-Prüfung von
`console.qdt.computer` und der dokumentierten IP `142.132.165.65` endete jeweils
vor der Anmeldung mit `Host key verification failed`. Im Repository ist kein
vertrauenswürdiger Fingerprint dokumentiert. Die Host-Key-Prüfung wurde nicht
umgangen, `known_hosts` nicht verändert und kein Produktionsdienst angefasst.

Quellbestand erneut geprüft. Der heutige lesende SSH-Versuch auf
`console.qdt.computer` scheiterte an Public-Key-Authentifizierung. Der letzte
bestätigte Live-Dienstestatus stammt vom [05.10.2026](PYTHON_RETIREMENT_2026-10-05.md);
keine erneute Bestätigung aktiver Dienste und keine Produktionsänderung heute.

| Bereich | Verbleibender Bedarf | Nächster Schritt |
| --- | --- | --- |
| Produktionsdienste | Zuletzt Django/uWSGI (`rmm`), ASGI (`daphne`), Celery und Celery Beat aktiv | SSH-Zugang wiederherstellen; Go-Jobs trocken prüfen, Python-Warteschlangen prüfen und Zuständigkeit kontrolliert übergeben |
| Freies altes Reporting | Jinja/ORM/Plotly/WeasyPrint bleiben 501; geprüfter Monats-PDF-Adapter liegt in `api/go` (`legacy-reports`, Migration 031) | Binary unter `/opt/rmm-go-trial/legacy-reports` ablegen, Timer über `native-schedules.sh` nach Celery-Drain aktivieren; weitere Vorlagen nur mit Fingerprint-Review |
| SNMP auf Geräten | API provisioniert native Launcher statt Python; Polling/`--dump`/`--scan` sind Go. Binary muss im Agent-ProgramDir liegen; Sites nach Auslieferung neu reparieren | Binary aus `build-agents` neben den Agent legen, Poller reparieren, Messwerte prüfen |
| Entwicklungswerkzeuge | 103 Python-Dateien unter `api/go/tools/` | Vergleichstests und Testhelfer bedarfsweise migrieren; keine Voraussetzung für den Go-API-Prozess |
| Alter Django-Quellbaum | Referenz, Vergleichstests und Rückfalloption | Bis zur vollständigen Betriebsübergabe aufbewahren |
| Kundenskripte | Frei gewählte Python-Skripte auf Zielgeräten | Unabhängig von der Backend-Migration behandeln |

## Bereits umgestellt

Die lokale Compose-API läuft als Go-Binary ohne Python-Paket im Runtime-Image.
Einrichtung, lokales Datenbank-Upgrade und Agent-Build besitzen native Go-Kommandos.
Heute wurde auch `docker/qdt-rmm/check_routes.py` ersetzt:

```sh
go run ./api/go/cmd/check-routes/main.go
```

Der Check verwendet ausschließlich GET ohne Anmeldung gegen `localhost:8088`.
Er erwartet einmal 200 und fünfmal 401; Weiterleitungen gelten als Fehler.
Antwortinhalte werden nicht ausgegeben und Cookies nicht weiterverwendet.
Go-Race-Tests für Erfolgsfall, falsche Statuscodes, Weiterleitungen und
Verbindungsfehler bestanden. Alle sechs Prüfungen am vorhandenen lokalen
Compose-Proxy bestanden. Das bestätigt Routing/Authentifizierungsschutz,
nicht die vollständige fachliche Funktion dieser Endpunkte.

Der Compose-Vertragstest ist ebenfalls Go-nativ (`go test ./api/go/deploy
-run '^TestCompose'`). Er rendert nur synthetische Konfiguration und startet
keine Dienste.

## Priorität

Zuerst die vorbereitete [Scheduler-Übergabe](NATIVE-SCHEDULER-HANDOVER.md)
(`native-schedules.sh`, `jobs.env.example`) abschließen. Ein vorhandenes Go-Binary
ersetzt noch keinen aktiven Python-Produzenten.
Die vier Altdienste erst nach Prüfung ihrer Verbraucher und der Warteschlangen
abschalten. Danach verbleibende Reporting-Funktionen und den Geräte-SNMP-Poller
migrieren. Weitere Testwerkzeuge sind nachrangig.
