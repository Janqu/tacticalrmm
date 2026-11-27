# Ticket-Workflow · 29.10.2026

Status: seit Release `qdt-service-desk-20261029-templates` produktiv auf der separaten Ticketseite; siehe [Live-Abnahme](SERVICE_DESK_TEMPLATES.md).

Historischer Vorbereitungsstand vor Wiederherstellung des Zugangs:
Der konfigurierte SSH-Sprungserver `mailpro.q-dt.de:22` verweigert Verbindungen.
Eine direkte Verbindung zum bekannten Ziel `rmm` wurde ebenfalls geprüft und die
Public-Key-Anmeldung abgelehnt. An Produktion wurden für diesen Workflow keine
Änderungen vorgenommen.

## Funktionsumfang

- Bearbeiter je Ticket; Kandidaten sind aktive menschliche Mitarbeiter mit
  `can_manage_sites` und Zugriff auf den Ticketstandort. Installer-/Agentenkonten
  werden ausgeschlossen. Auswahl und Speicherung prüfen dieselben Standortrechte.
- Team als frei editierbare Bezeichnung (maximal 80 Zeichen); keine eigene
  Gruppenberechtigung und keine neue Freigabe von Kunden- oder Standortzugriffen.
- Ticketarten Anfrage, Störung, Problem und Aufgabe.
- Bis zu 20 Schlagwörter mit jeweils 1–40 Zeichen; Unicode-Buchstaben/Ziffern,
  Unterstriche und Bindestriche. Normalisierung auf Kleinbuchstaben und Deduplikation.
- Optionale Fälligkeit: lokale Eingabe, Speicherung in UTC; überfällige offene Tickets
  werden hervorgehoben. Kein SLA-Kalender, automatische Eskalation oder Benachrichtigung.
- Ansichten Offene Vorgänge, Meine Tickets, Unzugewiesen, Überfällig, Geschlossen und
  Alle Tickets. „Meine“, „Unzugewiesen“ und „Überfällig“ schließen geschlossene aus.
- Filter für Priorität, exaktes Team und einzelnes Schlagwort; Sortierung nach
  Aktualisierung, Priorität oder Fälligkeit. Zähler gelten innerhalb der zugänglichen
  Standorte und berücksichtigen Suche/Kunde/Kategorie/Priorität/Team/Schlagwort,
  aber weder Statusfilter noch ausgewählte Ansicht.
- „Übernehmen“ öffnet den Editor mit dem eigenen Bearbeiter; erst Speichern schreibt.
- Versionskonflikte bleiben 409, Entwürfe bleiben im Editor. Kundenportalprojektionen
  enthalten weder Bearbeiter, Team, Schlagwörter noch interne Fälligkeiten.

## API und Migration

Vor dem neuen Backend `059_service_desk_workflow.sql` anwenden. Additive Spalten
in `go_service_record`, zwei partielle Indizes, keine Löschoperationen. Migration ist
wiederholbar und in `upgrade-database` und frischer Compose-Initialisierung enthalten.
Bestehende Tickets werden zu Anfragen, unzugewiesen, mit leerem Team und Schlagwörtern.

`GET /service_desk/assignees/?site=<id>` erfordert Ticket-Schreibrecht; unbekannte oder
nicht zugängliche Standorte liefern 404. Rückgabe: Array mit `id` und `username`.

Ticketlisten akzeptieren `view=all|active|mine|unassigned|overdue|closed`,
`priority=low|normal|high|urgent`, `team`, `tag` und `sort=updated|priority|due`.
Ohne `view` bleibt die bisherige API-Semantik „all“ erhalten. Zusätzlich liefern sie
`counts` und `current_user_id`. Die UI startet mit „Offene Vorgänge“.
Schreibfelder: `assignee_id` (oder null), `team`, `ticket_type`, `tags` (Stringarray),
`due_at` (RFC3339 oder null). Vorhandene Portal-/Mail-Funktionen bleiben erhalten.

## Verifikation

- PostgreSQL 18 in wegwerfbarer lokaler Docker-Instanz, Migration 059 zweimal;
  Tests für Normalisierung, ungültige Felder, Benutzer-/Standortrechte, Filter,
  Zähler, Reihenfolge, Leeren von Feldern und Versionskonflikte.
- Bestehende Tests für Portal, interne Notizen, öffentliche Antworten und
  Graph-Mailimport/-versand bestanden; neue interne Felder sind im Portal verborgen.
- `go test -race ./internal/httpapi ./internal/servicemail -run '^(TestService|TestIsolatedService|TestGraph)' -count=1`
  mit `TRMM_SERVICE_DESK_TEST_DSN` erfolgreich.
- 13 Frontendtests: `node --test tests/serviceDesk.test.mjs tests/portal.test.mjs`.
- Dedizierter Vite-Produktionsbuild und Go-Linux-amd64-Build erfolgreich.
- Browser-Abnahme mit tatsächlicher Vue-Komponente und klar markierten lokalen
  Beispieldaten: Zuweisung, Team, Art, Schlagwörter, Speichern, Übernehmen,
  Zähler und „Meine Tickets“. 390-px-Ansicht und Editor ohne horizontale Überbreite;
  keine beobachteten Konsolenfehler. Keine physische Mobilgeräteprüfung.
- Nachweise: `output/service-desk/workflow-desktop-20261029.png` und
  `output/service-desk/workflow-mobile-20261029.png`.

## Bereitgestelltes Release und spätere Aktivierung

Release-Paket: `/tmp/qdt-ticket-workflow-release-20261029.tar.gz` auf dem Arbeitsplatz.
Enthält nur den isolierten Service-Desk-Build, Migration 059, dedizierten Webbuild und
SHA-256-Manifest. Lokale Beispieldaten und Vorschau sind nicht Teil des Releases.

Sobald der bestehende SSH-Zugang wieder funktioniert:

1. Aktuellen Livezustand erneut lesen. Backups von Service-Desk-Daten, bisherigem
   Service-Desk-Binary und `/etc/nginx/sites-enabled/frontend.conf` erstellen;
   Haupt-/Installer-API-Prüfsummen und PIDs festhalten. Funktionierenden Rollback
   vor dem Wechsel vorbereiten und zeitlich begrenzt automatisch scharfstellen.
2. Manifest prüfen. Migration 059 als Datenbankbesitzer mit `ON_ERROR_STOP`, Transaktion
   und kurzem `lock_timeout` anwenden. Keine anderen ausstehenden Migrationen einspielen.
3. Den zu diesem Zeitpunkt aktiven Webroot in einen neuen Releaseordner kopieren.
   Nur `service-desk/index.html` und neue Dateien unter `service-desk/assets/` ergänzen.
   `service-desk/env-config.js` und `service-desk/theme-init.js` müssen die aktuellen
   Runtime-Dateien des Webroots enthalten. `/gOxamVmi.css` muss erhalten bleiben.
4. Ausschließlich `/opt/rmm-go-trial/service-desk-api` atomar ersetzen und
   `rmm-service-desk.service` neu starten. Haupt-API und Installer nicht austauschen.
   Anschließend nur den bestehenden Frontend-Webroot auf das neue Release ändern;
   `nginx -t`, dann Nginx neu laden. Keine DNS-/Caddy-/Portaländerung nötig.
5. Dienstgesundheit, anonyme 401-Antworten und isolierte 404-Agentenrouten prüfen.
   Authentifizierte Liste/Ansichten/Bearbeiterauswahl und vorhandene Einstellungen
   im Browser prüfen. Portal-Grenzen und unveränderte Haupt-API-Prüfsummen/PIDs prüfen.
   Erst nach erfolgreicher öffentlicher Abnahme den automatischen Rollback aufheben.

Rollback: altes Service-Desk-Binary und Frontendkonfiguration wiederherstellen,
Service Desk neu starten und Nginx-Konfiguration prüfen/neu laden. Die additiven
Spalten und Benutzerdaten erhalten; keinen alten Datenbankdump über neue Tickets spielen.
Microsoft-365-Zugangsdaten fehlen weiterhin; echter Mailabruf/-versand bleibt ungetestet.
