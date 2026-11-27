# Gestaffelte Agent-Updates

## Bedienung

Administratoren öffnen „Agents aktualisieren“, aktivieren den gestaffelten
Rollout und wählen Geräte, eine explizite Testgruppe (maximal 100),
Folgegruppengröße (1–100), Beobachtungszeit (5–120 Minuten), Zeitlimit sowie
eine bereits veröffentlichte ältere Rückfallversion. Die Zielversion kommt
aus der aktiven Release-Konfiguration. Die Rückfallversion muss unter dem
gleichen HTTPS-Release-Verzeichnis verfügbar sein. Beide Manifest-Prüfsummen
werden vor dem Start für jede benötigte Plattform festgeschrieben.

Es läuft genau ein globaler Rollout. Die Auswahl ist ein Snapshot, keine
sich später erweiternde dynamische Gerätegruppe. Eine neue Planung verlangt,
dass keine offenen Agent-Update-Aufträge existieren. Start, Pause, Fortsetzen
und Rückfall sind ausschließlich Administratoren erlaubt; Agenten- und
Installerkonten bleiben durch die vorhandene Authentifizierung ausgeschlossen.

Der Worker startet zunächst nur die Testgruppe. Jede weitere Gruppe wartet,
bis alle bisherigen Geräte die neue Version mit neuen Check-ins über die
Beobachtungszeit bestätigen. Ein Check-in darf höchstens fünf Minuten alt
sein. Versionsmeldung ohne neue Rückmeldung zählt nicht als Erfolg.
Ein fehlendes Gerät, Versionskonflikt, Zeitüberschreitung oder ein erneuter
Ausfall eines bereits bestätigten Geräts pausiert die weitere Verteilung.
Dies prüft Agent-Version und Erreichbarkeit, nicht alle Fernzugriffs- oder
Backup-Funktionen. Nicht ständig eingeschaltete Geräte separat planen.

Die Oberfläche aktualisiert den Status auf Knopfdruck; der Worker läuft auch
bei geschlossenem Browser weiter. Ein ruhender Worker lässt den Rollout
stehen. Eine Pause stoppt neue Gruppen, nicht bereits reservierte/übermittelte
Aufträge. Bei unsicherer NATS-Zustellung bleiben Aufträge erhalten. Fortsetzen
sendet diese nicht erneut; es verlängert nur die Beobachtung nach bewusster
Fehlerprüfung. Ein nach einem Prozessabbruch reservierter, aber nicht gesendeter
Auftrag muss deshalb zunächst untersucht werden. Es gibt keinen automatischen
Wiederholungsversuch bei unklarer Zustellung.

## Rückfallversion

„Rückfallversion starten“ ist eine explizite Administratoraktion. Alle zuvor
beauftragten Geräte müssen die neue Version und einen frischen Check-in
bestätigt haben; andernfalls wird die Aktion abgelehnt. Noch unberührte Geräte
werden ausgeschlossen. Die Rückfallversion wird in Gruppen mit denselben
Zustandsprüfungen verteilt. Ein unerreichbarer/defekter Agent kann sich dadurch
nicht selbst reparieren; dafür ist ein separater Wiederherstellungsweg nötig.

Nach erfolgreichem Rückfall bleibt die normale Update-Verteilung gesperrt,
damit die weiterhin konfigurierte fehlerhafte Zielversion nicht sofort wieder
installiert wird. Erst einen korrigierten Release veröffentlichen und dann
einen neuen expliziten Rollout anlegen. Nach erfolgreichem Vorwärts-Rollout
werden die bisherigen manuellen/automatischen Updates wieder freigegeben.

## Persistenz und Audit

`go_agent_rollout` speichert den aktiven Plan einschließlich festgeschriebener
Paket-Hashes, Gruppen, Aufträge, Zeitlimits und Beobachtungsbeginn. PostgreSQL-
Zeilensperren koordinieren API und Worker; Aufträge werden vor der NATS-
Veröffentlichung gespeichert. Manuelle und stündliche Go-Updates prüfen
innerhalb derselben Transaktion die globale Rollout-Sperre.

Bedienaktionen und Gruppen-/Zustandswechsel werden im vorhandenen
`logs_auditlog` festgehalten. Beim Ersetzen eines abgeschlossenen Plans wird
dessen Zustand im Audit mitgesichert. Die Auflösung ausstehender Aktionen
vergleicht jetzt deren eigene Zielversion und einen späteren Check-in; dadurch
wird ein Downgrade nicht wegen der globalen Latest-Version vorzeitig quittiert.

## API und Installation

- `GET /agents/rollout/`: aktueller Plan, ohne Aktionen auszulösen.
- `POST /agents/rollout/`: `agent_ids`, `canary_ids`, `fallback_version`,
  `batch_size`, `soak_minutes`, `timeout_minutes`.
- `POST /agents/rollout/pause/`, `/resume/`, `/rollback/`: Zustandsänderungen.
- `scheduled-jobs --job agent-rollout [--dry-run]`: ein Worker-Durchlauf.

Vor Aktivierung `agent-rollout.sql` auf der RMM-Datenbank anwenden, neue API,
Scheduler und Oberfläche gemeinsam bereitstellen. Der Scheduler benötigt
wie bisher `DATABASE_URL` und `NATS_URL`. `native-schedules.sh --render` enthält
nun `qdt-rmm-native-agent-rollout.timer` für einen Durchlauf pro Minute. Bei
bestehenden Installationen nur diese neue Timerdatei aus dem Render-Ergebnis
übernehmen; `--install` überschreibt absichtlich keine vorhandenen Units.
Anschließend den neuen Timer bewusst aktivieren. Die bestehenden Guards
verhindern gleichzeitige aktive Celery/Celerybeat-Produzenten.

Alle Update-Produzenten müssen die neue Version verwenden. Ein alter
Scheduler oder ein paralleler Python-Update-Prozess kennt die Sperre nicht.
Ohne Migration bleibt der bisherige Updateweg verfügbar; Rollouts können
nicht angelegt werden. Kein automatisches Schema-Update und keine Änderung
an der Produktion durch diese Quellcodeänderung.

## Prüfungen

`TRMM_REPORT_TEST_POSTGRES=1 go test -race ./internal/httpapi ./internal/jobs
-run 'TestRollout|TestManualAgentUpdate|TestPending'` prüft Zustandsübergänge,
Rechte, gespeicherte Aufträge, kein doppeltes Senden, Pause, Rückfall und Audit.
Die Datenbanktests verwenden ausschließlich den bestehenden lokalen Test-DSN
auf Port 55439. `go test native_schedules_test.go` im Verzeichnis `deploy`
prüft Timer, Besitzregeln und Fehler-Rollback des Installationsskripts.

Die Tests ersetzen keinen signierten Agent-Release und keine Windows-
Pilotinstallation. Bisher wurden keine Geräte durch diesen Ausbau aktualisiert.
