# Upstream-Abgleich vom 29. Oktober 2026

Fortschreibung: Die History-Paginierung wurde anschließend lokal umgesetzt.
Verhalten, Tests und Ausrollungsvoraussetzungen stehen in
[HISTORY_PAGINATION_2026-10-29.md](HISTORY_PAGINATION_2026-10-29.md).
Die nachfolgende Tabelle dokumentiert den ursprünglichen Prüfstand.

## Ergebnis

Geprüft wurden die aktuellen Tactical-RMM-Releases und der lokale QDT-Quellstand.
Dies ist eine Übernahmebewertung; es wurden keine Produktfunktionen geändert oder
ausgerollt. Der Arbeitsbaum enthält umfangreiche bestehende Änderungen. Aussagen
über lokale Implementierungen sind keine neue Prüfung des produktiven Stands.

Quelle: [Upstream-Releases](https://github.com/amidaware/tacticalrmm/releases).
Aktuell ist v1.6.1 vom 27. Oktober 2026. Gegenüber v1.6.0 korrigiert es Aktionen
auf Offline-Agenten. Der größere Funktionsumfang kommt aus v1.6.0: nativer
Dateibrowser einschließlich ZIP-Operationen und fortsetzbarer Transfers,
History-Paginierung, Worker-Überwachung, macOS-Agent-Signierung sowie
Terminal-/WebSocket-Korrekturen. v1.5.x brachte bereits das native Terminal,
Login-Drosselung, SMTP-465- und Windows-Update-Korrekturen.

Unsere API ist eine eigene Go-Implementierung. Das aktuelle Frontend liegt in
`/Users/jqueisser/Projekte/tacticalrmm-web`, der eigene Agent laut README in
`/Users/jqueisser/Projekte/rmmagent`. Ein pauschales Zusammenführen mit den
Upstream-Python-/Celery-Änderungen ist deshalb keine geeignete Update-Strategie.

## Bewertung und Reihenfolge

| Priorität | Funktion | Lokaler Befund und Übernahme |
|---|---|---|
| 1 | History-Paginierung durchgängig verwenden | Die Go-API bietet `/agents/v2/:agent_id/history/` mit `count`, `next`, `previous`, `results`, Standardgröße 100 und Maximum 1000. Die Oberfläche lädt weiterhin die alte Array-Antwort vollständig. Frontend auf serverseitige Seiten umstellen, danach verbleibende v1-Verbraucher erfassen und den alten Zugriff kontrolliert begrenzen/ablösen. |
| 1 | Monitoring für native Jobs | `/core/v2/status/` prüft noch Celery-Queues und alte Dienstnamen. Eigene Go-Worker und externe Timer brauchen tatsächliche letzte erfolgreiche Läufe, Alter und Fehlerstatus. Die bloße Erreichbarkeit der API genügt nicht. Keine erfundenen Celery-Heartbeats ergänzen. |
| 2 | Eigenes Dateibrowser-Recht | Dateirouten hängen an `can_use_mesh`, Schreiboperationen zusätzlich an `can_send_cmd`. Ein separates Recht benötigt Schema, einmalige Bestandsübernahme, Rollenmodell/-editor, API-/Ticket-Prüfung und Frontend-Menüs. Wiederholte Migrationen dürfen später entzogene Rechte nicht erneut vergeben. |
| 2 | ZIP-Download und Entpacken | Keine entsprechenden nativen Dateirouten gefunden. Agent, API und Frontend müssen gemeinsam erweitert werden; einschließlich Pfadprüfung, Ressourcenlimits, Abbruch und Audit. Nicht durch beliebige Shellbefehle aus der Oberfläche ersetzen. |
| 2 | Dateitransfers vervollständigen | Chunk-Transfers, Prüfsummen und Upload-Wiederaufnahme sind bereits implementiert. Das Frontend speichert Upload-Checkpoints und erlaubt erneute Dateiauswahl nach Neuladen. Download-Pause/-Resume und Verhalten über Agent-/Serverneustarts separat nachweisen. |
| 3 | Dashboard-Verbindung nach erneuter Anmeldung | Der WebSocket-Helfer hält eine gemeinsame Verbindung mit beim Erstellen gesetztem Token. Logout-/Login-Lebenszyklus mit Tokenwechsel testen; aus dieser Stelle allein ist ein Fehler noch nicht bewiesen. |
| 3 | macOS-Signierung | Laut `docker/qdt-rmm/SIGNING.md` sind eigene macOS-Builds unsigniert. Eigene Apple-Identität und Signierpipeline nötig. Upstream-Signaturen lassen sich nicht auf eigene Agent-Binaries übertragen. |

## Bereits vorhanden oder getrennt zu prüfen

- Natives Terminal mit globalen/gerätespezifischen Shell-Defaults und eigenem
  `can_use_terminal`; natives Dateilisten/Anlegen/Umbenennen/Löschen und Transfers
  in `api/go/internal/httpapi/agent_file_browser.go`.
- Login-Drosselung über Redis in `login_throttle.go`; TLS-Verbindung für SMTP 465
  in `internal/mailer/smtp.go`. Vorhandensein ersetzt keine vollständige Parität.
- Terminaleingaben werden in der Go-Sitzung nacheinander veröffentlicht. Die
  Reihenfolge bis zum tatsächlichen Agenten muss separat nachgewiesen werden.
- Offline-Aktionen aus v1.6.1 benötigen einen Vergleich der konkreten betroffenen
  Upstream-Pfade mit unseren eigenen Queue-/RPC-Pfaden; kein Blind-Patch.
- OS-Installer, Node/Python/Celery- und MeshCentral-Updates betreffen andere
  Betriebswege. Maßgeblich ist unsere native Betriebsdokumentation, insbesondere
  `PYTHON_RETIREMENT_2026-10-28.md`. Eine neue Remote-Desktop-Lösung ist im
  betrachteten Upstream-Release lediglich angekündigt.

## Nachweise und Umsetzungsvorschlag

Belegstellen: `agents_reads.go` (`agentHistory`, `pageSize`), `core_status.go`,
`agent_file_browser.go`, `ws_agent_terminal.go`; im Schwesterfrontend
`src/api/agents.js`, `src/components/agents/HistoryTab.vue`,
`src/components/agents/remotebg/NativeFileBrowser.vue` und
`src/websocket/websocket.ts`.

21 vorhandene Go-Tests zu Dateien, Transferdaten, Terminal und History-Helfern
bestanden mit:

```sh
cd api/go
rtk go test ./internal/httpapi -run 'Test(File|AgentFile|ParseFile|LegacyFile|EffectiveTerminalShell|Terminal|ExplicitTerminalShell|History|ScriptHistory)' -count=1
```

Der erste Lauf war für zwei Terminaltests durch das Socket-Verbot der Sandbox
blockiert; der anschließende freigegebene Lauf bestand vollständig. Kein neuer
Produktiv-, Datenbankintegrations- oder End-to-End-Agententest wurde durchgeführt.

Empfohlener erster Umsetzungsschritt ist die vollständige History-Paginierung:
Seitenwechsel, Agentwechsel bei laufender Anfrage, Fehlerbehandlung und klarer
CSV-Exportumfang müssen gemeinsam umgesetzt und getestet werden. Anschließend
native Job-Gesundheit und getrennte Dateibrowser-Rechte. ZIP- und Download-Resume
bilden ein eigenes, mit der Agent-Version abgestimmtes Paket.
