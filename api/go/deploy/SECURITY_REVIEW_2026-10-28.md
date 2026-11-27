# Sicherheitsprüfung vom 28. Oktober 2026

Geprüft wurde der aktuelle lokale Arbeitsstand einschließlich nicht eingecheckter
Änderungen. Schwerpunkt: Go-API, Authentifizierung, Kontoverwaltung, Rollen,
MCP/OAuth, Agentenaufnahme, Dateiübertragung und Fernwartung. Die drei
Anwendungsbefunde sind durch Nachverfolgung des Quellcodes belegt; ihre
Angriffsketten wurden nicht gegen eine laufende Datenbank oder Produktion ausgeführt.
Es wurden keine Anwendungsdateien, Zugangsdaten oder Systemeinstellungen geändert.

## 1. Hoch / P1: API-Schlüssel-Leserecht ermöglicht Rechteübernahme

**Nachweis:** `internal/httpapi/server.go:241` erlaubt GET
`/accounts/apikeys/` mit `can_list_api_keys`. `internal/httpapi/apikeys.go:37–50`
liest sämtliche Schlüssel ohne Benutzer-/Kundenfilter und gibt `Key: row.Key`
vollständig zurück. `internal/accounts/auth.go:76–89` akzeptiert diese Werte als
`X-API-KEY` und lädt den jeweiligen Schlüsselinhaber samt dessen Rolle.

**Voraussetzung und Auswirkung:** Ein Benutzer mit diesem Leserecht kann die
Identität eines anderen aktiven Schlüsselinhabers übernehmen, sofern dessen
Schlüssel nicht abgelaufen ist. Ein vorhandener Superuser-Schlüssel ermöglicht
entsprechend Superuser-Zugriff. Eine tatsächliche Belegung mit solchen Schlüsseln
wurde heute nicht geprüft.

Auch die Verwaltung ist relevant: `validateAPIKey` prüft beim Feld `user` nur,
ob das Zielkonto existiert (`apikeys.go:168–184`). Ein Verwalter kann einen
Schlüssel einem höher privilegierten Konto zuordnen. Mit zusätzlichem Leserecht
oder einem bereits bekannten Schlüssel wird daraus ebenfalls Rechteübernahme.

**Behebung:** Listen nur mit Metadaten und maskierter Kennung ausgeben; neue
Schlüssel einmalig beim Erstellen anzeigen und als Verifier speichern.
Schlüsselerstellung und Neuzuordnung für fremde/höher privilegierte Konten
ausdrücklich begrenzen. Betroffene Integrationen bei Schema-/UI-Änderungen
berücksichtigen. Bereits offengelegte Schlüssel nach Prüfung ihrer Nutzer rotieren.

**Regressionstest:** Ein Leser erhält keine nutzbaren Schlüssel anderer Benutzer;
ein eingeschränkter Verwalter kann keine Superuser-Identität erzeugen oder übernehmen.

## 2. Hoch / P1: TOTP-Einrichtungstoken hat volle Kontorechte

**Nachweis:** Bei leerem TOTP-Schlüssel erzeugt POST `/v2/checkcreds/` nach
Kennwortprüfung einen normalen `accounts.Token` mit drei Minuten Ablaufzeit
(`internal/httpapi/login.go:152–208`). Es gibt keinen separaten Tokenzweck im
Modell (`internal/accounts/models.go`, Typ `Token`) und keine Beschränkung auf
TOTP-Einrichtung in `Authenticator.Authenticate`. Beim ersten authentifizierten
Aufruf wird seine Datenbank-Ablaufzeit sogar auf fünf Stunden verlängert
(`internal/accounts/auth.go:64–71`). Die Rolle bestimmt sofort die normalen Rechte.

**Voraussetzung und Auswirkung:** Ein Angreifer kennt das Kennwort eines aktiven,
für lokalen Login zugelassenen Kontos ohne eingerichtetes TOTP, etwa nach einem
Reset oder vor der Ersteinrichtung. Er kann sofort geschützte API-Funktionen
entsprechend der Kontorolle nutzen, ohne den zweiten Faktor einzurichten oder zu
bestätigen. **Dies ist kein nachgewiesener Bypass eines bereits eingerichteten TOTP.**

**Behebung:** Ein zweckgebundenes, kurzlebiges Einrichtungsticket verwenden, das
nur die MFA-Einrichtung erlaubt und nicht automatisch verlängert wird. Ein normales
Sitzungstoken erst nach erfolgreicher Bestätigung des ersten TOTP ausgeben.

**Regressionstest:** Einrichtungsticket wird an normalen API-Routen abgelehnt,
bleibt kurzlebig und wird nach bestätigter Einrichtung verbraucht.

## 3. Hoch / P1: Kennwort-/MFA-Reset entzieht gestohlenen Tokens nicht den Zugriff

**Nachweis:** `internal/httpapi/user_settings.go:65–92` ändert Kennwort oder
TOTP-Schlüssel über `updateSelf`/`updateUser`, ohne vorhandene Knox-Tokens zu
widerrufen. Die administrativen Reset-Aliase in `user_actions.go` benutzen
ebenfalls `updateUser`. `internal/accounts/auth.go` prüft Token-Digest, Ablauf,
Kontostatus und Rolle; eine Bindung an Kennwort-/MFA-Version fehlt. Fortlaufende
Nutzung verlängert die Sitzung. Explizite Löschung gibt es separat in
`httpapi/accounts.go` über Logout/Sitzungslöschung.

Zusätzlich verlangen die eigenen Kennwort-/TOTP-Reset-Routen nur eine bestehende
Authentifizierung und lokale Kontozuordnung (`server.go:246–247`), keine erneute
Kennwort-/TOTP-Prüfung. Damit kann auch ein nutzbarer API-Schlüssel das eigene
Kennwort und MFA verändern. `setupTOTP` gibt bei leerem Schlüssel das neue Geheimnis
direkt zurück (`user_settings.go:31–62`).

**Voraussetzung und Auswirkung:** Ein Angreifer besitzt bereits einen gültigen
Token oder API-Schlüssel. Ein Kennwort-/MFA-Reset allein beendet einen bestehenden
Tokenzugriff nicht; der Angreifer kann außerdem die Anmeldedaten selbst verändern.

**Behebung:** Für eigene Änderungen einen frisch bestätigten zweiten Faktor bzw.
eine geeignete erneute Anmeldung verlangen. Bei Sicherheits-Resets bestehende
Sitzungstokens atomar widerrufen; bei MFA-Wiederherstellung auch die passende
Strategie für OAuth-Grants festlegen. API-Schlüssel dürfen keinen allgemeinen
Ersatz für die erneute Benutzeranmeldung bilden. Administrator-/Notfallabläufe
ausdrücklich berücksichtigen.

**Regressionstest:** Alter Token wird nach Kennwort-/MFA-Reset abgelehnt;
gewöhnlicher Sitzungstoken/API-Schlüssel allein genügt nicht zum MFA-Austausch.

## 4. Abhängigkeiten und Build-Werkzeugkette: zwölf Scannerbefunde

`govulncheck` v1.8.0 wurde aus lokal vorhandenem Quellcode mit der aktuellen
Go-Werkzeugkette gebaut, weil das installierte Scannerbinary mit Go 1.24 die
neueren Quellen nicht verarbeiten konnte. Der vollständige Scan von `api/go`
erfolgte mit **Go 1.27.1**, Scanmodus `source`, Ebene `symbol`, Datenbankstand
**27.10.2026, 21:16:18 UTC**. Er meldet zwölf unterschiedliche Schwachstellen
mit Symboltreffern sowie weitere Treffer ohne nachgewiesenen Symbolaufruf.

| Befund | Korrektur laut Scanner |
| --- | --- |
| GO-2026-6860: quadratischer Aufwand beim Zusammenführen von HTML-Textknoten in `golang.org/x/net` 0.57.0 | `golang.org/x/net` ab 0.62.0 |
| GO-2026-6809: zusätzliche Sperre kompromittierter Zwischenzertifikate in `crypto/x509` | Go 1.27.3 |
| GO-2026-6599, 6600: Kontextbehandlung in `html/template` | Go 1.27.2 |
| GO-2026-6603, 6605, 6610, 6611, 6613, 6617: HTTP-Verarbeitung, Ressourcenverbrauch, Verbindungsdesynchronisation | Go 1.27.2; für betroffene `x/net`-HTTP/2-Pfade mindestens 0.60.0 |
| GO-2026-6607: ECH-Verarbeitung in TLS | Go 1.27.2 |
| GO-2026-6608: Speichergrenzen bei MIME-Headern | Go 1.27.2 |

Ein konkreter Anwendungspfad ist `legacyHistoryPDF` → `html.Parse`
(`internal/httpapi/legacy_report_history.go:19`, GO-2026-6860). Die vorhandene
16-MiB-Grenze ersetzt keine Korrektur der quadratischen Parserkomplexität.
Die praktische Angreifbarkeit jedes einzelnen Scannerpfads wurde nicht getestet.

Die Go-Befunde beschreiben die **lokale Build-Werkzeugkette**. Welche Go-Version
Produktivbinärdateien enthalten, wurde nicht ermittelt. `api/go/Dockerfile:1`
verwendet den beweglichen Tag `golang:1.27-alpine`; dieser beweist keine konkrete
Patchversion eines vorhandenen Images.

Empfohlen: mindestens Go 1.27.3 und `x/net` 0.62.0 einsetzen, neu bauen und den
Scan sowie relevante Tests wiederholen. Rohdaten liegen lokal unter
`/private/tmp/qdt-security-govulncheck-2026-10-28.json` (temporär).
Quellen: [Go-Schwachstellendatenbank](https://vuln.go.dev/),
[GO-2026-6809](https://pkg.go.dev/vuln/GO-2026-6809),
[GO-2026-6860](https://pkg.go.dev/vuln/GO-2026-6860).

## Verifikation und Grenzen

Zwei gezielte Testläufe bestanden: Authentifizierung/Passwortvektoren, anonyme
Zugriffe, MCP-Ausführungsrechte, Fernwartungsverbote sowie OAuth-PKCE und interne
Authentifizierungsgrenze, SSO-CSRF, fremde WebSocket-Origins, Installer-Scope,
Manifestvalidierung, Downloadtickets und NATS-Provisionierungsrechte. Diese Tests
sind bestehende Schutzprüfungen; sie widerlegen die oben beschriebenen Lücken nicht.
Lokale Test-Listener erforderten die Ausführung außerhalb der Netzwerksandbox.

Keine Live-Prüfung des Produktivservers, seiner Firewall, Backups oder
Benutzer-/Schlüsselbelegung. Keine vollständige Prüfung des Python-Altbestands,
der Git-Historie auf Geheimnisse, sämtlicher Frontends oder aller Agentenplattformen.
Keine Datenbank-Integrationstests und keine Exploitversuche gegen Kundengeräte.
Der Bericht ist eine gezielte Quellcodeprüfung, keine vollständige Sicherheitsfreigabe.
