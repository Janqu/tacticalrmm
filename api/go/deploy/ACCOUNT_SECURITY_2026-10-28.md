# Account-Sicherheitskorrekturen – 28. Oktober 2026

Lokale Umsetzung der drei Anwendungsbefunde aus
[SECURITY_REVIEW_2026-10-28.md](SECURITY_REVIEW_2026-10-28.md).
Keine Ausrollung und keine Änderungen an Produktionsdaten oder laufenden
Anwendungsdiensten. Die Datenbanktests verwenden eigens gestartete lokale
PostgreSQL-/Redis-Container ohne Produktionsdaten.

## Verhalten

- API-Schlüssellisten enthalten ausschließlich Metadaten. Ein neuer Schlüssel
  wird einmalig im Erstellungsdialog angezeigt. In `accounts_apikey.key` wird
  ausschließlich `sha256:<hex>` gespeichert; der Hash selbst kann nicht als
  API-Schlüssel verwendet werden. Benutzer mit Verwaltungsrecht verwalten ihre
  eigenen Schlüssel; nur Benutzer-/Rollen-Superuser verwalten fremde Schlüssel.
- `/v2/checkcreds/` liefert bei fehlendem TOTP `setup_token` statt `token`.
  Das Ticket wird mit `setup_only=true` gespeichert, läuft nach drei Minuten ab
  und wird nicht verlängert. Es gilt nur für TOTP-Einrichtung und Logout.
  Es erzeugt keine Django-Sitzung. Ein normales Token wird erst durch
  `/v2/login/` nach erfolgreicher TOTP-Prüfung ausgegeben; dabei werden die
  Einrichtungstickets verbraucht. Der Web-Client hält Einrichtungstickets nur
  im Speicher und behandelt sie nicht als angemeldete Sitzung.
- Eigene und administrative Kennwort-/MFA-Resets benötigen ein normales
  Sitzungstoken sowie `current_password` und `twofactor` des ausführenden
  Benutzers. API-Schlüssel reichen dafür nicht aus. Die Versuche werden über
  den vorhandenen Redis-Limiter pro Benutzer gemeinsam über alle Reset-Aliase
  begrenzt. Fehlender Limiter führt zur Ablehnung.
- Alle Reset-Aliase benutzen denselben transaktionalen Widerruf: Knox-Sitzungen
  und Einrichtungstickets des Zielbenutzers werden gelöscht, dessen
  MCP-OAuth-Grants widerrufen. Audit und Kennwort-/MFA-Änderung rollen bei einem
  Widerrufsfehler gemeinsam zurück. Andere Benutzer bleiben angemeldet.
- Offene Kommando- und Terminal-WebSockets prüfen vor weiteren Aktionen erneut
  und schließen auch im Leerlauf nach erneuter Autorisierungsprüfung
  (alle fünf Sekunden; Datenbankprüfungen haben ein Zeitlimit). Bestehende
  Dashboard-/Fernsteuerungsprüfungen greifen ebenfalls auf den widerrufenen
  Datenbankzustand zu. Bereits gestartete Agentenbefehle werden dadurch nicht
  rückgängig gemacht.

Die API-Aufrufer wurden im lokalen Schwester-Repository
`/Users/jqueisser/Projekte/tacticalrmm-web` angepasst. Das hier bereits vor Beginn
gelöschte `frontend/` wurde nicht wiederhergestellt. Der alte Python-Vergleich
prüft für die absichtlich geänderten Account-Endpunkte keine Gleichheit mit
dem unsicheren Altverhalten mehr; die nativen `TestAccountSecurity*`-Tests prüfen
stattdessen die neuen Sicherheitsverträge. Vorhandene SNMP-Provisionierungs-
und Test-Fixtures berücksichtigen die Schlüssel-Hashes.

## Migration und Verträglichkeit für eine spätere Ausrollung

`052_account_security.sql` ist in Compose-Neuinitialisierung und
`cmd/upgrade-database` aufgenommen. **Sie wurde nicht auf einer vorhandenen
Anwendungsdatenbank ausgeführt.**

Die Migration muss vor der neuen API angewendet werden; der angepasste Web-Client
gehört zum selben Wechsel. Sie erweitert die Schlüsselspalte und hasht vorhandene
Schlüssel, ohne deren externen Wert zu ändern: Integrationen können ihre bisherigen
Schlüssel weiter verwenden. Der SNMP-Launcher benötigt weiterhin das Original im
standortbezogenen Keystore; dessen Verwaltungsrechte bleiben entsprechend sensibel.

Beim erstmaligen Hinzufügen von `setup_only` beendet die Migration vorhandene
Dashboard-Sitzungen, weil ältere Einrichtungstokens nicht zuverlässig erkennbar
sind. Installer-Konten und ihre von Deployment-Datensätzen referenzierten Tokens
bleiben erhalten. Eine Wiederholung der Migration widerruft keine neuen Sitzungen
und hasht Schlüssel nicht erneut. Diese Eigenschaften sind durch Datenbanktests
abgedeckt.

Vor einer späteren Anwendung ist eine Datenbanksicherung erforderlich: Die
Umstellung von Klartext auf Hash ist nicht umkehrbar. Ein isoliertes Zurücksetzen
auf eine ältere Go-/Python-API ist anschließend nicht kompatibel mit den
Schlüssel-Hashes. Bereits anderweitig kopierte Schlüssel werden durch die
Umstellung nicht ungültig; bei vermuteter Offenlegung ist zusätzlich zu rotieren.
Kennwortänderungen rotieren Integrationsschlüssel nicht automatisch.

Die neuen Reset-Dialoge verlangen eigene lokale Anmeldedaten plus TOTP.
Administratoren, die ausschließlich SSO verwenden, benötigen für diese lokalen
Reset-Aktionen derzeit ein berechtigtes lokales Administratorkonto mit TOTP;
ein gesonderter OIDC-Step-up-Ablauf wurde nicht ergänzt. Die bisherige eigene
Kennwort-/MFA-Verwaltung für SSO-Konten war bereits eingeschränkt.

## Abhängigkeiten

Die Go-API erfordert Go **1.27.3**; auch der Docker-Build ist auf
`golang:1.27.3-alpine` festgelegt. CI übernimmt die Version aus `go.mod`.
`golang.org/x/net` wurde auf **0.62.0** aktualisiert, mit den erforderlichen
Updates von `x/crypto` auf 0.58.0, `x/text` auf 0.43.0, `x/sys` auf 0.49.0 und
`x/sync` auf 0.24.0. Die globale Homebrew-Go-Installation wurde nicht verändert.

Der erneute `govulncheck` meldet **keine Schwachstelle in aufgerufenen oder
importierten Paketen**. Auf Modulebene bleibt GO-2026-5932 für das nicht
importierte, veraltete `x/crypto/openpgp`; dafür nennt die Datenbank keine
Korrekturversion. Das ist kein verbliebener Aufrufbefund dieser Anwendung.

## Verifikation

- Gesamte Go-Testsuite mit Race Detector und `go vet ./...` bestanden.
- Neue Account-Integrationstests mit echtem PostgreSQL/Redis und Race Detector:
  Einrichtungsticket-Scope/Ablauf, erfolgreiche MFA-Anmeldung, einmalige
  Schlüsselausgabe, Hash-Replay-Ablehnung, fremde Schlüsselzuordnung,
  alle Reset-Aliase, OAuth-/Sitzungswiderruf, Drosselung über Aliase,
  Schließen offener WebSockets, atomarer Rollback und wiederholbare Migration.
- Web-Client: TypeScript-Prüfung und Vite-Build bestanden; beide neuen
  ausführbaren MFA-Store-Regressionstests bestanden.
- Gesamte Web-Testsuite: 243 von 246 bestanden. Drei unabhängige Fehler liegen
  in `tests/takeControl.test.mjs`, das unveränderte Fernsteuerungsquellen isoliert
  auswertet (unter anderem fehlender Harness-Wert `remoteStreamResolutions`).
  Diese Dateien wurden für die Sicherheitskorrektur nicht verändert.
- Der zusätzliche ESLint-Aufruf konnte wegen einer bestehenden
  Versions-/Konfigurationsinkompatibilität nicht starten:
  `vuePlugin.configs.flat/recommended is not iterable`.
- Angepasste Python-Hilfsskripte wurden auf Syntax geprüft; der vollständige
  Python-Differenziallauf und ein Live-Agent-Smoke-Test wurden nicht ausgeführt.

Die neuen Account-Datenbanktests sind im bestehenden GitHub-CI-Workflow verankert.
Der lokale Build wurde nicht in einen laufenden Dienst kopiert oder veröffentlicht.
