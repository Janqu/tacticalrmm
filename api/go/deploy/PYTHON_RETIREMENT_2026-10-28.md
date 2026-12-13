# Produktiver RMM-Betrieb ohne Python

Stand 28.10.2026, Europe/Berlin. Live geprüft über SSH-Alias `rmm`
(`rmm.q-dt.de`). Diese Prüfung ersetzt die widersprüchlichen älteren Statusnotizen.

## Befund und Änderung

uWSGI war wieder aktiv: nginx leitete `/api/v3/` und `/api/v4/` noch an Django.
Die anderen öffentlichen APIs liefen bereits über Go. Celery, Beat und Daphne
waren abgeschaltet, der alte tägliche Server-Backup benötigte dennoch `manage.py`.

Die Agent-Callbacks laufen jetzt über `rmm-go-callbacks.service` auf
`127.0.0.1:18086`. Haupt-API, Installer, Service Desk und deren bestehende Routen
wurden beibehalten. nginx besitzt keinen aktiven `uwsgi_pass` mehr.

Ältere Agents starten unbedingt einen Timer aus `checkin_syncmesh`; ohne dieses
Feld konnte Go ihren Dienst mit einem Nullintervall zum Absturz bringen. Go
liefert wieder ein positives Intervall, alte Mesh-Callbacks bleiben ohne Aktion.
Die bisherigen Nushell-/Deno-Konfigurationsflags wurden für diese Callbacks übernommen.

`QDT_BACKGROUND_WORKERS_ENABLED=false` deaktiviert nur die Hintergrund-Worker der
Callback-Instanz. Die bestehenden Featureflags zum Schreiben neuer Ereignisse
in native Queues bleiben aktiv. Der Hauptdienst besitzt weiter die Versand-Worker.
Das neue Flag ist standardmäßig true; bestehende Starts behalten ihr Verhalten.

Die fehlenden Migrationen 027, 039 und 040 wurden transaktional unter dem
bestehenden Anwendungs-DB-Owner eingespielt. Ein erster Lock-Timeout wurde
vollständig zurückgerollt; der anschließende Versuch bestand. Neue USB-Ereignisse
werden erfolgreich gespeichert. Reale Check-Rückmeldungen von etwa 11 und 13 MB
lieferten nach der Korrektur HTTP 200. Nur PATCH `/api/v3/checkrunner/` hat eine
16-MiB-Grenze; die normale 4-MiB-Grenze anderer APIs bleibt bestehen.

## Abgeschalteter Bestand

`rmm`, `daphne`, `celery`, `celerybeat` und `trmm-staging-django` sind inaktiv und
maskiert. Die ursprünglichen Unit-Dateien und die RMM-venv sind privat archiviert:

`/opt/rmm-go-trial/python-retirement-20261028/`

`/rmm/api/env` existiert nicht mehr. Die Go-Dienste und nativen Timer wurden mit
diesem Zustand geprüft. Die Celery-Guards der Timer funktionieren auch mit den
maskierten Units: `ActiveState=inactive`.

Die 42.398 liegengebliebenen Nachrichten wurden unverändert mit Redis RENAMENX
nach `qdt:retired:celery:20261028` archiviert. `celery`, `unacked` und
`unacked_index` sind leer. Es wurde nichts gelöscht oder pauschal nachgesendet.
Die Queue besteht aus alten Matrix-Meldungen, Entwarnungs-E-Mails und Mesh-Abgleichen.
Eine spätere Auswertung kann die gesicherten JSON-Daten ohne Python lesen.

Die alten Installer-/Updater-/Restore-Skripte sind auf diesem Go-Server gesperrt.
`/rmm/backup.sh` delegiert auf den nativen Backup. System-Python wird nicht
deinstalliert: es ist von der RMM-venv getrennt und kann für Betriebssystemdienste
benötigt werden. Der alte Django-Quellbaum bleibt Referenz und enthält noch
statische/private Dateien, die Go/nginx verwenden.

## Jobs und Nachweise

- Authentifizierte Live-Abfragen gegen Vertreter aller 15 vorhandenen
  Agent-Versionsgruppen: Konfiguration, Check-Intervall und Check-Runner erfolgreich.
  Fehlende Anmeldung gibt 401; ein fremder Agent-Pfad mit gültigem Token gibt 404.
- PostgreSQL-Integrationstests ausgeführt, nicht übersprungen: Enrollment,
  Agent-Status, Check-/Task-Ergebnisse, Skript-E-Mail-Abschluss, Legacy-Notizen und
  Reboot-Deduplizierung bestanden. Worker-Flag und Body-Grenzen separat getestet.
- Die veraltete Enrollment-Testvorbereitung enthält jetzt die benötigten
  Rollenfelder und einen lokalen TLS-Release-Server mit Manifest/Artefakt-Prüfung.
- Compose-Vertrag grün; die fehlenden Fresh-Install-Mounts 041, 045 und 050 ergänzt.
- Native Timer liefen nach der Maskierung mit Exitcode 0 weiter.
- Der bisher fehlende Inventar-Digest ist nach Dry-run mit null fälligen Einträgen
  wieder täglich 06:30 UTC geplant.
- Der einzige aktive alte Monatsbericht wurde nativ als private PDF-Vorschau
  erzeugt: 142 Agents, kein Versand; nächster Termin 01.11.2026 09:00 UTC.
- Öffentliche Oberfläche HTTP 200; große reale Check-Rückmeldungen HTTP 200.

Die Prüfung ersetzt keinen neuen interaktiven Login-/SSO-Test oder einen
vollständigen Bare-metal-Neuaufbau. Einzelne 401 von bereits ungültigen
Geräte-Tokens werden weiterhin abgewiesen; Tokens wurden nicht pauschal erneuert.
Während der Umstellung/Restore-Last gab es Client-Abbrüche (nginx 499).
Die abschließende Stichprobe enthielt nur erfolgreiche Rückmeldungen und schnelle
401 für ungültige Tokens; keine neuen 413/5xx. Das ist eine begrenzte Beobachtung,
keine Zusage, dass alle Geräte und seltenen Abläufe vollständig getestet wurden.

## Backup und Wiederherstellung

Native Werkzeuge auf Produktion:

- `/usr/local/sbin/qdt-rmm-server-backup`
- `/usr/local/sbin/qdt-rmm-server-restore-check BACKUP_DIRECTORY`
- `qdt-rmm-server-backup.timer`, täglich 00:00 UTC; ersetzt den alten tactical-Cron.
- Verschlüsselung (age/gpg), Offsite-Hook und Restore verschlüsselter Backups:
  [SERVER_BACKUP.md](SERVER_BACKUP.md).

Erste private Sicherung: `/rmmbackups/native/20261027T232707Z`, rund 3,9 GB.
Sie enthält Custom-Dumps beider Datenbanken, DB-Rollen, Go-Binaries, wirksame
nginx-/systemd-/Umgebungskonfiguration, Zertifikate, Frontend und Agent-Artefakte,
Cron-/Unit-Zustand sowie die alte Queue als JSON und Redis-Dump. Prüfsummen wurden
verifiziert. Keine Secrets gehören in dieses Protokoll.

Die vollständige RMM-Datenbank wurde isoliert zurückgespielt und danach wieder
entfernt. Nachgewiesen: 628 Agents, 645 Benutzer, 629 persistente Tokens. Keine
Produktionsdatenbank wurde beim Test ersetzt. Die nachträgliche native Umstellung
liegt zusätzlich in `native-cutover.tar.gz`; die drei nach dem Snapshot benötigten
Migrationen stehen in `native-migrations.sql`, beide mit Prüfsummen im Backup.
Der Restore-Check berücksichtigt diese Zusätze ebenfalls.
Auch dieser finale Restore einschließlich Zusatzmigrationen und Archivprüfung
bestand; die temporären Datenbanken wurden wieder entfernt. API-Binary SHA-256:
`6aff9b00f4544a647390ea414e19025223afa4a4854efa9c5da44bda33c5ec30`.

Im Katastrophenfall zunächst auf einem getrennten Server mit passenden
PostgreSQL-/nginx-/Redis-/NATS-Versionen wiederherstellen. Rollen und Datenbanken
mit nativen PostgreSQL-Werkzeugen zurückspielen; die Konfiguration/Binaries aus
`runtime.tar.gz`, danach gegebenenfalls `native-cutover.tar.gz` übernehmen. Die
zusätzliche SQL-Datei transaktional auf die wiederhergestellte RMM-DB anwenden.
Den Anwendungs-DB-Owner und seine Rechte erhalten. Die native tactical-Crontab
übernehmen und Python-Units maskiert lassen, bevor Go-Dienste/Timer aktiviert werden.
Die archivierte Celery-Queue niemals als automatisch auszuführende Queue importieren.

Die neuen vollständigen Sicherungen werden nicht automatisch gelöscht. Bei rund
4 GB pro Lauf müssen Aufbewahrung und externe Ablage passend dimensioniert werden.
Der Backup verweigert neue Läufe unter 10 GiB freiem Speicher, um Datenbankplatz
zu reservieren. Die alten Sicherungen bleiben unangetastet.

## Rückfall

Vor jedem Rückfall zunächst laufende native Arbeit und Queues abgleichen.
Die privaten `retired-units/`, `python-venv` und `rmm.conf.before` erlauben den
gezielten uWSGI-Rückfall: ursprünglichen venv-Pfad/Unit wiederherstellen, nur
`rmm` entmaskieren und starten, nginx-Konfiguration validieren und zurückladen.
Celery/Beat nicht pauschal starten und keine historischen Meldungen nachsenden.
Die Go-Datenbank, Tokens und zusätzliche additive Tabellen bleiben erhalten.
