# Zentrale Auftragsverwaltung und API-Sicherheitsprüfungen

Stand: 18.10.2026. Lokale Implementierung; keine produktive Aktivierung.

## Bedienung und API

Im Aktivitätsmenü öffnet „Zentrale Auftragsverwaltung“ die neuesten 200 sichtbaren Agent-Updates, Softwareinstallationen und Restores/Integritätsprüfungen. Filter nach Auftragsart und offenen Zuständen, automatische Aktualisierung alle zehn Sekunden. Ein Restore zeigt die tatsächlich gemeldeten Datei- und Byte-Zähler. Updates und Installationen zeigen den vorhandenen Abschlussnachweis, keinen geschätzten Prozentwert.

- `GET /operations/?kind=restore&limit=100`: erlaubte Aufträge; `kind` optional, `limit` 1–200.
- `GET /operations/restore/123/`: einzelner Auftrag. Weitere Arten: `update`, `software`.
- `POST /operations/restore/123/cancel/`: Abbruch anfordern. Der bestehende Restore-Abbruch-Endpunkt nutzt denselben Handler.

IDs wie `restore-123` referenzieren die bestehende Datenbankzeile. Es gibt keine zusätzliche Queue. Die IDs bleiben bei Browser- und Verbindungsneustarts gleich, solange die ursprünglichen Datensätze aufbewahrt werden. Die Übersicht liefert keine Schlüssel, Zugriffstoken oder rohen Agent-Ausgaben.

## Rechte und Sicherheitschecks

Updates benötigen Pending-Action-Lese-/Verwaltungsrechte plus `can_update_agents`; Software benötigt Pending-Action-Lese-/Verwaltungsrechte plus Software-Lese-/Verwaltungsrechte. Restores benötigen `can_restore_backups`. Installer- und Agent-Benutzer dürfen die zentrale Übersicht, Restore-Starts und Restore-Abbrüche auch mit versehentlich zu weit gesetzten Rollen nicht verwenden.

Die zentrale Restore-Abfrage und der Abbruch prüfen sowohl Quellstandort als auch Zielgerät. Fremde oder unbekannte IDs liefern 404. Der Agent-Callback wird ausschließlich dem authentifizierten Ziel-Agent zugeordnet. Negative Zähler, ungültige Zustände, rückläufiger Fortschritt und widersprüchliche Meldungen zu abgeschlossenen Aufträgen werden abgelehnt. Eine identische Abschlussmeldung darf wiederholt werden.

Diese Prüfung umfasst die Auftrags-Endpunkte und ihre Restore-Integration. Sie ist kein vollständiger Penetrationstest aller RMM-Endpunkte und keine Geräteprüfung von Defender, Firewall oder BitLocker.

## Doppelaktionen und Verbindungsabbruch

Restore-Starts sperren die Ziel-Agent-Zeile in einer kurzen Datenbanktransaktion. Gleichzeitig identische aktive Anfragen erhalten denselben Auftrag; andere aktive Aufträge derselben Art auf demselben Ziel blockieren den Start mit 409. Unbestätigte Zustellung bleibt aktiv und wird nicht automatisch neu versendet. Eindeutig nicht versendete Aufträge werden als fehlgeschlagen markiert.

Der neue Agent beansprucht den Auftrag über `start: true` am Status-Callback, bevor er Daten liest oder wiederherstellt. Nur ein Übergang von queued nach running darf diesen Start bestätigen. Geht die Antwort verloren, startet der Agent vorsichtshalber nicht; der Serverstatus bleibt ungeklärt und muss geprüft werden. Es gibt keine Exactly-once-Garantie für alte Agents. Nach Abschluss darf eine ausdrücklich erneut gesendete Restore-Anfrage einen neuen Auftrag erzeugen.

Abbruch wird dauerhaft als `cancel_requested_at` gespeichert und über NATS gesendet. Wiederholte Abbruchanfragen senden nicht erneut. Zusätzlich erhält der neue Agent den Abbruchwunsch bei Fortschrittsmeldungen; damit geht ein Abbruch vor dem Start nicht verloren. Erst die Agent-Meldung setzt den Auftrag auf canceled. Große Einzeldateien und alte Agents können die Bestätigung verzögern. Ein verlorener abschließender Callback wird derzeit nicht dauerhaft auf dem Agent nachgesendet.

Offene Update-/Installationsaufträge können nicht mehr durch Löschen ihrer Pending-Action-Zeile scheinbar abgebrochen werden. Ein sicherer Prozessabbruch für Updates und Installationen ist noch nicht implementiert.

## Zeitgrenzen

30 Minuten für Updates/Installationen und 24 Stunden für Restores sind Beobachtungsfristen der Übersicht. Überfällig heißt nicht beendet und löst keine Wiederholung aus. Der neue Restore-Agent hat zusätzlich einen kooperativen 24-Stunden-Context (Integritätsprüfung 23 Stunden); Netzwerk-/Betriebssystemoperationen müssen den Abbruch unterstützen. Kein hartes Prozess-Kill und keine automatische Rückabwicklung.

## Aktivierung

1. Bestehende Backup-Migrationen einschließlich `017_backup_restores.sql` und `026_backup_verification.sql` müssen vorhanden sein.
2. `deploy/central-operations.sql` auf die API-Datenbank anwenden, bevor die neue API startet. Die Migration ergänzt Spalten und einen Index; sie löscht keine Aufträge.
3. API und Web-Frontend gemeinsam veröffentlichen.
4. Den aktualisierten Agent zunächst in einer Testgruppe prüfen und danach ausrollen. Der Schutz gegen erneute Ausführung und dauerhaftes Abbruch-Polling benötigt diesen Agent. Neue Agents akzeptieren die alte Callback-Antwort, erhalten dort aber keinen dauerhaften Startschutz.

## Reproduzierbare Prüfungen

API: `TRMM_SCHEDULED_JOBS_TEST_POSTGRES=1 TRMM_REPORT_TEST_POSTGRES=1 go test -race ./internal/httpapi -run 'Test(Operation|BackupDeltaReplicaAndRestorePostgres)' -count=1` gegen die isolierte lokale Testdatenbank auf Port 55439. Prüft anonyme Zugriffe, Rechte, Quell-/Zielscope, fremde Callback-IDs, ungültige Eingaben, terminale Zustände, doppelte Startmeldungen, konkurrierende Claims, Abbruchwiederholung und Offenhalten aktiver Pending Actions.

Agent: `go test ./agent -run '^TestRestore(StartClaim|RejectedStart)' -count=1`. Prüft Startprotokoll, alte Callback-Kompatibilität, gespeicherten Abbruch und fehlende Ausführung nach abgewiesenem Start.

Frontend: Vue-Compiler und Assert-Selbstcheck für veraltete Antworten, Filter, Abbruchbestätigung und geschlossenes Dialogfenster; anschließend Produktionsbuild. Ein interaktiver Browser- und Windows-Pilottest bleibt vor Veröffentlichung erforderlich.
