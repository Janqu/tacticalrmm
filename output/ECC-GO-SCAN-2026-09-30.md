# ECC Go Review – 30.09.2026

**Nachprüfung: Alle sechs Codebefunde im lokalen eigenständigen Backend behoben.** Kein Deployment vorgenommen. Die nachfolgenden Befundbeschreibungen dokumentieren den ursprünglichen Scanstand.

Korrekturen und Nachweise:

- Report-Import kompiliert wieder. Der ausgeführte Importtest deckt Export/Import, Ablehnung nicht unterstützter Assets und Rückrollen ab. Dabei wurde zusätzlich die zentrale Behandlung verschachtelter Validierungsfehler auf HTTP 400 korrigiert.
- Alle geheimen Einstellungsfelder erhalten einen festen Platzhalter. Speichern erhält den aktuellen Datenbankwert auch nach paralleler Passwortänderung; Ersetzen und Löschen bleiben möglich. Die Antwort setzt `Cache-Control: no-store`.
- Globale Mesh-Logins sind nur für Benutzer- oder Rollen-Superuser erlaubt. Andere Benutzer benötigen synchronisierte Mesh-Identitäten.
- Alarmaktionen verwenden `runscriptfull`. Die mitgelieferte History-ID wird ignoriert; maßgeblich bleibt die serverseitig beanspruchte ID. Ein lokaler MessagePack-Peer prüft Antwortformat, Ergebnisablage und diese Bindung.
- Geschlossene Streamkanäle beenden Befehle mit einer Fehler-/Abschlussmeldung; auch der Terminal-Empfänger prüft den Kanalabschluss.
- Mehr als zwei Minuten alte Recovery-Claims werden als fehlgeschlagen/ungeklärt abgeschlossen, ohne Wiederholung. Neue ausdrückliche Aufträge sind danach möglich; laufende Claims bleiben reserviert.

**Erfolgreich:** `go vet ./...`, `go build ./...`, `go test -race ./...` sowie gezielte PostgreSQL-Regressionstests mit Race-Detector (`TRMM_REPORT_TEST_POSTGRES=1`, Testcontainer auf Port 55439). Alle sechs genannten Fehlerbereiche wurden geprüft; weitere Opt-in-Integrationen bleiben deaktiviert.

Der nun ausführbare vollständige Symbolscan mit Govulncheck v1.8.0 meldet für das eigenständige Backend **0 betroffene aufgerufene Symbole und 0 betroffene importierte Pakete**. Die vier unten genannten Meldungen verbleiben ausschließlich auf Modulebene. Keine Abhängigkeiten aktualisiert. Die zuvor dokumentierte Inkompatibilität der installierten Zusatzlinter bleibt bestehen.

Geprüft wurde der lokale Arbeitsstand einschließlich unversionierter Dateien. Schwerpunkt: `output/qdt-rmm-go` (Basiscommit `845e020`, mit zahlreichen lokalen Änderungen). Ergänzende automatisierte Prüfungen: `api/go` und Root-Modul/NATS-Dienst. Der Befund beschreibt nicht automatisch den produktiv ausgelieferten Stand.

Vorgehen nach [ECC](https://github.com/affaan-m/ecc), installiertem Skill `source-command-go-review` und dessen Go-Reviewer: statische Analyse, Race-Tests, Abhängigkeitsprüfung sowie manuelle Prüfung von Authentifizierung, Rollen, Mesh, Streams und Hintergrundjobs. ECC AgentShield prüft Agentenkonfigurationen und wurde für diesen Anwendungsscan nicht verwendet.

## 1. P1 – Syntaxfehler verhindert den Build der eigenständigen Anwendung

Fundstelle: [legacy_report_transfer.go:30](qdt-rmm-go/internal/httpapi/legacy_report_transfer.go#L30).

Im Import von Report-Vorlagen wird der äußere `if`-Block für `bundle["assets"]` nicht geschlossen. Der Compiler interpretiert deshalb die folgende Funktion `importLegacyRecord` als unzulässige verschachtelte Deklaration.

**Nachweis:** `go vet ./...` und `go test -race ./...` melden `legacy_report_transfer.go:41:6: syntax error: unexpected name importLegacyRecord, expected (`. Betroffen sind `internal/httpapi`, API, Scheduled Jobs und Legacy-Report-Kommando.

**Kleinste Korrektur:** Fehlende schließende Klammer ergänzen, Datei formatieren, Build und vollständige Tests erneut ausführen. Weitere durch diesen Fehler verdeckte Buildfehler sind damit noch nicht ausgeschlossen.

## 2. P1 – Reine Einstellungsleser erhalten globale Zugangsdaten

Fundstellen: [core_settings.go:58](qdt-rmm-go/internal/httpapi/core_settings.go#L58), [Routenprüfung:298](qdt-rmm-go/internal/httpapi/core_settings.go#L298).

`readCore` lädt die vollständige Datenbankzeile. `getCoreSettings` maskiert nur `open_ai_token` und `minimax_token`; `mesh_token`, `smtp_host_password` und `twilio_auth_token` bleiben in der JSON-Antwort. GET `/core/settings/` verlangt nur `can_view_core_settings`.

**Auswirkung:** Ein Benutzer mit Leserechten erhält auch konfiguriertes Authentifizierungsmaterial externer Dienste. Insbesondere ist der Mesh-Schlüssel zur Erstellung von Login-Tokens geeignet. Die separate Liste `coreSecretFields` schützt Auditdaten, nicht die HTTP-Antwort.

**Nachweis:** Datenprojektion und Routenberechtigung im Code verfolgt; keine echten Geheimnisse abgerufen. Bestandsproblem, keine erst durch den aktuellen Diff eingeführte Regression.

**Kleinste Korrektur:** Alle geheimen Felder in Antworten entfernen oder maskieren; beim Schreiben unveränderte Platzhalter erhalten. Mit einer Rolle testen, die ausschließlich Einstellungsleserechte besitzt.

## 3. P1 – Globaler Mesh-Login umgeht die Standortbegrenzung

Fundstellen: [agent_mesh.go:53](qdt-rmm-go/internal/httpapi/agent_mesh.go#L53), [login.go:24](qdt-rmm-go/internal/mesh/login.go#L24).

Voraussetzungen: `sync_mesh_with_trmm=false`, ein globales Mesh-Konto mit weitergehenden Geräterechten sowie ein standortbeschränkter RMM-Benutzer mit `can_use_mesh`.

Der Handler prüft den angefragten Agenten korrekt, erstellt danach aber ein Login-Token für `core.MeshUsername`. Dieses enthält Benutzer und Zeit, jedoch keine Bindung an den erlaubten Agenten. `gotonode`, `viewmode` und `hide` sind URL-Parameter und keine serverseitige Berechtigungsbegrenzung.

**Auswirkung:** Der Benutzer kann die Navigation ändern und die Rechte des globalen Mesh-Kontos verwenden. Reichweite hängt von dessen tatsächlich eingerichteten Rechten ab.

**Nachweis:** Tokeninhalt, Handler und Berechtigungsprüfung im Code verfolgt; kein Zugriff auf fremde Geräte durchgeführt. Konfigurationsabhängiges Bestandsrisiko, auch im Python-Vorgänger vorhanden.

**Kleinste Korrektur:** Globalen Fallback für eingeschränkte Benutzer verweigern oder ausschließlich synchronisierte Mesh-Identitäten mit entsprechend begrenzten Rechten verwenden.

## 4. P1 – Agenten-Alarmaktionen verwenden das falsche Antwortformat

Fundstellen: [alert_actions.go:183](qdt-rmm-go/internal/httpapi/alert_actions.go#L183), [Antwortverarbeitung:214](qdt-rmm-go/internal/httpapi/alert_actions.go#L214). Gegenprüfung im lokalen Agenten: `../rmmagent/agent/rpc.go:699–754` relativ zum Workspace.

Der Worker sendet `func: "runscript"`, erwartet aber eine strukturierte Antwort mit stdout, stderr, Rückgabecode und Laufzeit. Der Agent antwortet bei `runscript` mit einem String; erst `runscriptfull` liefert das erwartete Objekt.

**Auswirkung:** Auch erfolgreich ausgeführte Skripte werden vom Alarmworker als `uncertain` gespeichert. Die Ergebnisfelder des Alarms bleiben ungesetzt. Fehler- und Wiederherstellungsaktionen teilen diesen Pfad; ein separater Agent-History-Callback behebt die Alarmprojektion nicht.

**Nachweis:** Sendeweg, Decoder und tatsächliches Agentenprotokoll gegeneinander geprüft. Kein Skript auf realen Geräten gestartet.

**Kleinste Korrektur:** `runscriptfull` verwenden und einen Regressionstest mit dem tatsächlichen Wire-Antwortformat ergänzen.

## 5. P2 – Befehls-Timeout kann WebSocket-Endlosschleife auslösen

Fundstellen: [agent_stream.go:150](qdt-rmm-go/internal/httpapi/agent_stream.go#L150), [Empfänger:270](qdt-rmm-go/internal/httpapi/agent_stream.go#L270).

Wenn der Befehls-Context nach `timeout+2s` endet, kann `readAgentStream` den Kanal schließen, ohne das abschließende Fehlerereignis zu senden. Der Empfänger liest mit `event := <-events` und prüft nicht, ob der Kanal geschlossen ist.

**Auswirkung:** Wiederholte Nullwerte erzeugen fortlaufend leere Nachrichten mit `cmd_id`. Der aktive Stream wird nicht zurückgesetzt; neue Befehle werden in dieser Sitzung als bereits laufend abgewiesen. Das hängt davon ab, welchen bereiten Zweig der Producer bei Cancellation auswählt.

**Nachweis:** Kanalabschluss und Timeoutpfad vollständig verfolgt; kein Live-Lasttest. Der Terminal-Empfänger hat ebenfalls keine `ok`-Prüfung, besitzt aber einen anderen Abbruchpfad und wird deshalb nicht als zusätzlicher bestätigter Ausfall gezählt.

**Kleinste Korrektur:** Mit `event, ok := <-events` lesen; bei Kanalabschluss den Befehl stoppen und genau eine Abschluss-/Fehlermeldung senden. Geschlossenen Kanal als Regression testen.

## 6. P2 – Abgebrochene Recovery-Jobs blockieren spätere Versuche dauerhaft

Fundstellen: [agent_recovery_queue.go:77](qdt-rmm-go/internal/httpapi/agent_recovery_queue.go#L77), [Statuswechsel:92](qdt-rmm-go/internal/httpapi/agent_recovery_queue.go#L92), [018_agent_recovery.sql:12](qdt-rmm-go/migrations/018_agent_recovery.sql#L12).

Der Worker speichert `sending` vor der Ausführung. Nach Prozessabsturz oder fehlgeschlagenem abschließendem Datenbank-Write bleibt dieser Status bestehen. Weitere Abfragen wählen nur `pending`; auch die Ablaufprüfung erreicht `sending` nicht. Der eindeutige Index reserviert Agent/Modus für beide Statuswerte.

**Auswirkung:** Spätere explizite Bulk-Recovery-Aufträge für dasselbe Paar werden durch `ON CONFLICT DO NOTHING` verworfen, selbst wenn der alte Auftrag längst abgelaufen ist.

**Reproduktionsfall aus dem Code:** Einen alten `sending`-Eintrag mit abgelaufenem `expires_at` hinterlassen, Worker und erneuten Bulk-Auftrag ausführen: Eintrag bleibt reserviert. In diesem Scan nicht gegen eine Datenbank ausgeführt.

**Kleinste Korrektur:** Veraltete `sending`-Einträge nach maximaler Ausführungsdauer plus Sicherheitsabstand als fehlgeschlagen/ungeklärt abschließen. Keine automatische Wiederholung möglicherweise bereits ausgeführter Befehle; neue ausdrückliche Aufträge wieder zulassen.

## Automatisierte Prüfungen und Grenzen

Toolchain: `go1.27.1 darwin/arm64`. Sandbox-bedingte Cache-/Portfehler wurden durch Wiederholung außerhalb der Sandbox von Anwendungsfehlern getrennt.

| Bereich | Prüfung | Ergebnis |
|---|---|---|
| Eigenständiges Backend | `go vet ./...` | Durch Syntaxfehler blockiert |
| Eigenständiges Backend | `go test -race ./...` | HTTP-API und abhängige Programme bauen nicht; übrige getestete Pakete bestanden ohne Race-Meldung |
| `api/go` | `go vet ./...` | Bestanden |
| `api/go` | `go test -race ./...` | Bestanden |
| Root/NATS | `go vet . ./natsapi`, `go test -race . ./natsapi` | Bestanden; keine Tests in diesen Paketen |
| Root, unbeschränkt | `go vet ./...`, `go test -race ./...` | Agent-SNMP-Patch wird unbeabsichtigt mit erfasst; dessen `gosnmp`-Dependency fehlt im Root-Modul |
| Zusatzscanner | Installiertes `staticcheck`, `golangci-lint` | Nicht verwertbar: Werkzeuge mit älterem Go gebaut, inkompatibel zu Go 1.27; zusätzlich Syntaxfehler |
| `api/go` | Govulncheck v1.8.0, Symbolscan | 0 betroffene aufgerufene Symbole; 0 betroffene importierte Pakete; 4 Meldungen nur auf Modulebene |
| Root/NATS | Govulncheck v1.8.0, Symbolscan auf `. ./natsapi` | 0 betroffene aufgerufene Symbole; 0 betroffene importierte Pakete; 22 Meldungen nur auf Modulebene |
| Eigenständiges Backend | Govulncheck v1.8.0, Modulscan | 4 Meldungen in `x/crypto v0.54.0`; keine Aussage zur Erreichbarkeit der betroffenen Symbole |

Der installierte ältere Govulncheck konnte Go 1.27 nicht analysieren; anschließend wurde v1.8.0 über `go run` verwendet. Der Modulscan des eigenständigen Backends wurde aus `internal/accounts` gestartet, da das Modulwurzelverzeichnis keine Go-Dateien enthält.

Die vier Modulmeldungen betreffen [GO-2026-6355](https://pkg.go.dev/vuln/GO-2026-6355), [GO-2026-6354](https://pkg.go.dev/vuln/GO-2026-6354), [GO-2026-6303](https://pkg.go.dev/vuln/GO-2026-6303) und [GO-2026-5932](https://pkg.go.dev/vuln/GO-2026-5932). Die ersten drei betreffen SSH (Fix laut Scanner spätestens v0.56.0); die letzte das eingestellte OpenPGP-Paket. Keine direkten SSH-/OpenPGP-Imports im eigenständigen Anwendungscode gefunden. Der Modulscan ist kein Nachweis für ausnutzbare Lücken; nach Buildkorrektur ist dort ein vollständiger Symbolscan erforderlich.

Opt-in-Integrationstests mit PostgreSQL, Redis, Docker und echten NATS-Brokern wurden nicht aktiviert. Kein vollständiger Penetrationstest, keine Produktionsabfragen oder Deployments. Die manuellen Befunde sind codebasiert, soweit nicht ausdrücklich ein ausgeführter Test genannt ist. Ein bestandener Race-Lauf deckt nur tatsächlich durchlaufene Testpfade ab.
