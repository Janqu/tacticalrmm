# Kundenportal und Microsoft-365-Ticketeingang

Produktivstand: **29.10.2026**, Portal: **https://portal.q-dt.de**.
Service Desk, Einstellungsverwaltung, DNS und HTTPS sind live. Support-Mailadresse
und Microsoft-App-Zugang sind noch nicht eingetragen; der Maildienst ist deaktiviert.

## Live-Rollout 29.10.2026

- Release: `qdt-service-settings-20261029-1793255698`.
- Service: `rmm-service-desk.service`, weiterhin nur `127.0.0.1:18085`.
- Migration 055 angewendet, API-Rolle `cetvwjar` mit gezielten Tabellen-/Sequenzrechten;
  DELETE nur für den Verbrauch/Widerruf von Portal-Token ergänzt.
- Persistenter Speicher `/var/lib/qdt-rmm/service-desk` (0700), JSON-Datei 0600,
  Eigentümer `tactical`; Systemd-Drop-in erlaubt ausschließlich dort Schreibzugriffe.
- Interner Webroot `/var/www/rmm/releases/qdt-service-settings-20261029-1793255698`.
  Alle vorhandenen Basisdateien bis auf den dedizierten Service-Desk-Einstieg
  stimmen weiterhin mit dem vorherigen Patch-Management-Release überein.
- Portal-Webroot `/var/www/qdt-customer-portal/releases/qdt-service-settings-20261029-1793255698`.
  DNS-A-Eintrag `portal.q-dt.de` auf `142.132.165.65`, HTTPS-Zertifikat über Caddy.
  Der Portalhost veröffentlicht nur Portal-APIs; Staff-APIs liefern dort 404.
- Authentifizierte Browserabnahme mit bestehender `jqueisser`-Sitzung:
  Einstellungsformular sichtbar und schreibbar, Speichern erfolgreich (Version 2),
  Werte nach Neustart des separaten Dienstes erneut geladen. Keine Testtickets,
  Kontakte, Zugangsdaten oder ausgehenden Nachrichten angelegt.
- Haupt-API und Installer wurden weder ersetzt noch neu gestartet; Prüfsummen
  und Prozess-IDs vor/nach dem Rollout wurden verglichen.
- Vollständige Datenbanksicherung (unkomprimiertes Custom-Format, 7.48 GB),
  separate Ticketdaten-Sicherung und Rückfallskript unter
  `/var/backups/qdt-service-settings-20261029-1793255698/`.
  `VERIFIED` und `acceptance.json` dokumentieren die Abnahme. Manuell rücksetzbar
  mit `python3 .../rollback.py`; additive Tabellen und Einstellungen bleiben erhalten.
- Der erste Caddy-Systemd-Reload überschritt das Zeitlimit und löste den Rückfall
  erfolgreich aus. Der zweite Durchlauf mit direktem `caddy reload --config ...`
  wurde abgenommen; der automatische Rückfalltimer ist jetzt deaktiviert.
- Der Einstellungsspeicher ist in `/usr/local/sbin/qdt-rmm-server-backup` enthalten.
  Der erste komprimierte Vollsicherungslauf wurde wegen Zeitüberschreitung als
  `database-before.incomplete` markiert; maßgeblich ist `database-before.dump`.

Wichtig für separate Web-Builds: Vite setzt die Laufzeitskriptpfade auf
`/service-desk/env-config.js` und `/service-desk/theme-init.js` um. Beide Dateien
aus dem aktiven Basisrelease in das Service-Desk-Verzeichnis übernehmen, ebenso
das referenzierte Basisstylesheet erhalten. Keine lokalen Platzhalter für die
Produktions-API-Adresse ausrollen.

## Einstellungen in der Oberfläche

Unter **Tickets → Portalzugänge und E-Mail-Eingang verwalten → Portal und
Microsoft 365 einrichten** können globale Administratoren Portaladresse,
Supportpostfach, Tenant-ID, App-ID und Client-Secret speichern sowie den
Maildienst aktivieren oder deaktivieren. Eingaben dürfen zunächst als
deaktivierter Entwurf gespeichert werden. Zum Aktivieren müssen sämtliche
Microsoft-Felder ausgefüllt sein; die tatsächliche Microsoft-Freigabe ist
anschließend am Postfach zu prüfen. Eine leere Portaladresse deaktiviert den
Portalzugang.

Ein leeres Secret-Feld behält das bisherige Secret bei. Ein neuer Wert ersetzt
es; „Gespeichertes Secret entfernen“ entfernt es ausdrücklich. Das Secret wird
nicht an den Browser zurückgegeben. Gleichzeitige Änderungen werden über eine
Dateisperre und Versionsprüfung vor gegenseitigem Überschreiben geschützt.
Fehlerhafte Konfigurationsdateien pausieren die Verarbeitung.

Einmalig `SERVICE_DESK_SETTINGS_DIR` auf ein persistentes Verzeichnis setzen,
das nur dem Dienstbenutzer zugänglich ist (0700). Der Dienst erzeugt darin
`service-desk.json` mit 0600 und ersetzt sie atomar. Dieses Verzeichnis gehört
in die vertrauliche Serversicherung. Der Compose-Stack richtet dafür bereits
das Volume `service-desk-settings` ein. Bei nativen Diensten das Verzeichnis
vorab mit dem passenden Dienstbenutzer als Eigentümer anlegen und den Dienst
nach der erstmaligen Freischaltung aktualisieren/starten.

Gespeicherte Oberflächeneinstellungen haben Vorrang vor den bisherigen
Umgebungsvariablen und bleiben bei Neustarts erhalten. Laufende API-Prozesse
lesen Änderungen automatisch; der Mailworker übernimmt sie beim nächsten
Durchlauf, normalerweise innerhalb von 30 Sekunden. Bereits laufende Anfragen
können noch fertig werden. Wartende Antworten verwenden beim Versand die dann
aktive Postfachkonfiguration. DNS, TLS-Zertifikat und Reverse Proxy müssen
weiterhin zur gewählten Portaladresse passen; das Formular provisioniert sie
nicht.

## Verhalten

Der interne Service Desk bleibt unter `/tickets`. Dort werden Portalzugänge
mit persönlicher E-Mail-Adresse und einem Standort freigeschaltet. Jeder
freigeschaltete Kontakt sieht **alle freigegebenen Tickets seiner Firma**,
einschließlich anderer Standorte derselben Firma. Neue Anfragen erhalten den
Standort des Kontakts. Eine Adresse kann nur einer Firma zugeordnet sein.
Adressen/Standorte bestehender Kontakte sind unveränderlich: alten Zugang
sperren und die Zuordnung ausdrücklich administrativ prüfen, falls ein Wechsel
notwendig ist. Kontakte können keine RMM-Geräteaktionen ausführen.
Die Firma wird dauerhaft an Zugang und Ticket gebunden. Wird ein Standort später
einer anderen Firma zugeordnet, wandern bestehende Portalrechte und freigegebene
Inhalte nicht mit; die abweichende Zuordnung benötigt administrative Prüfung.

Bestehende Tickets bleiben intern. Die ausdrückliche Ticketfreigabe veröffentlicht
Titel, Beschreibung und öffentliche Kommentare für die gesamte Firma. Vorhandene
Kommentare bleiben interne Notizen. Neue Mitarbeiterkommentare sind ebenfalls
standardmäßig intern; nur ausdrücklich freigegebene Kundenantworten werden
veröffentlicht und für den ausgewählten Anfragenden zum E-Mail-Versand eingereiht.
Ohne zugeordneten Anfragenden erfolgt kein E-Mail-Versand. Das Portal veröffentlicht
keine Gerätekennungen oder internen Ticketzuordnungen. Wissensartikel bleiben intern.

Das Portal meldet Kunden über einen angeforderten Einmallink an: 15 Minuten gültig,
nach ausdrücklicher Bestätigung verbraucht. Sitzungen gelten acht Stunden,
sind als Hash in einer separaten Tabelle gespeichert und verwenden ein Secure/
HttpOnly/Host-only/SameSite=Strict-Cookie. Kunden erhalten keinen RMM-Account und
keinen RMM-API-Token. Sperren eines Kontakts beendet seine Portalzugänge; jede
Anfrage prüft den aktuellen Freigabestatus. Schreibzugriffe benötigen außerdem
`X-Portal-Request: 1`. IP-Limits gelten pro API-Prozess, Login-Mails zusätzlich
höchstens einmal je Minute und Kontakt datenbankweit. Antworten der Login-API
verraten keine registrierten Adressen; der Versand läuft außerhalb der Antwort.
Bei unterbrochenem Login-Mailversand kann der Nutzer nach einer Minute neu anfordern.

## Microsoft 365

Ein explizit konfiguriertes Exchange-Online-Postfach wird alle 30 Sekunden über
Microsoft Graph abgerufen. Die App benötigt Anwendungszugriff für **Mail.Read**
(einschließlich Inhalt) und **Mail.Send**. Zugang auf genau das Supportpostfach
beschränken, vorzugsweise über [Exchange Application RBAC](https://learn.microsoft.com/en-us/exchange/permissions-exo/application-rbac).
RBAC- und separat erteilte Entra-Rechte wirken additiv: eine unbeschränkte
Entra-Freigabe darf die Postfachbeschränkung nicht aushebeln. Positivtest auf das
Supportpostfach und Negativtest auf ein fremdes Postfach vor Aktivierung durchführen.

Der Graph-Zugriff nutzt den [Client-Credentials-Flow](https://learn.microsoft.com/en-us/entra/identity-platform/v2-oauth2-client-creds-grant-flow).
Tenant-ID, App-ID und Postfach stehen in der Serverkonfiguration; das Client-Secret
liegt ausschließlich in der lesegeschützten Einstellungsdatei oder optional in
einer separaten Secret-Datei für die Umgebungs-Konfiguration, jeweils Modus 0600
unter dem Dienstbenutzer. Beispiel: `api/go/deploy/service-desk.env.example`. Die konkrete
Supportadresse wurde noch nicht festgelegt. Ein halbfertiger Mailzugang wird beim
Start abgewiesen; ohne aktivierten Mailzugang bleibt der Mailworker untätig.

Die [Delta-Abfrage](https://learn.microsoft.com/en-us/graph/delta-query-messages)
speichert Folge-URLs nach jedem erfolgreich verarbeiteten Paket atomar mit den
Eingängen. Microsoft-Antworten/Token werden nicht geloggt. Nur HTTPS-Folge-URLs
für dasselbe Postfach auf graph.microsoft.com werden akzeptiert; Redirects werden
nicht verfolgt. Immutable IDs und eine Datenbank-Eindeutigkeit verhindern
doppelte Verarbeitung bei wiederholten Abrufen. Das erste Aktivierungsdatum
bleibt auch bei Abruffehlern erhalten. Ältere Post wird beim initialen Durchlauf
übersprungen; große vorhandene Postfächer benötigen zunächst mehrere Abrufe.
Mails werden weder gelöscht noch verschoben oder als gelesen markiert.

Bekannte freigeschaltete Absender erzeugen ein freigegebenes Ticket und eine
Eingangsbestätigung mit Ticketnummer. Antworten werden über `[QDT #123]` im
Betreff oder die bekannte Graph-Konversation einem Ticket zugeordnet; die
Firmenzugehörigkeit wird dabei erneut geprüft. Fremde Ticketreferenzen erteilen
keinen Zugriff: es entsteht eine eigene Anfrage der zugeordneten Firma. Eine
Kundenantwort öffnet geschlossene Tickets erneut. Der Mailabsender dient nur
der Zuordnung, niemals der Portal-Anmeldung; Exchange-Antispam/Antispoofing bleibt
Teil der Postfachkonfiguration. Automatische Antworten und Nachrichten des
Supportpostfachs selbst werden nicht zu Tickets.

Unbekannte Absender bleiben erhalten und erscheinen ausschließlich für globale
Administratoren unter „Portalzugänge und E-Mail-Eingang“. Nach ausdrücklicher
Kontaktfreischaltung übernimmt der nächste Import die Zuordnung. Überlange oder
ungültige Inhalte bleiben mit Prüfhinweis im Eingang erhalten. Anhänge bleiben
im ursprünglichen Supportpostfach; Tickets zeigen einen Hinweis darauf.

Öffentliche Mitarbeiterantworten werden über das konfigurierte Postfach versandt.
Vor dem Versand werden Kontaktfreigabe, Ticketfreigabe, Firma und Anfragender
erneut geprüft. Wartende Nachrichten verfallen nach 24 Stunden. Nach einem
mehrdeutigen oder fehlgeschlagenen Sendeversuch erfolgt **kein automatischer
Neuversand**. Der Adminbereich zeigt betroffene Ticketnummern, Empfänger und
Status. Erst mit „Gesendete Elemente“ und ggf. Exchange-Nachverfolgung abgleichen,
bevor ein Administrator einen einzelnen Versand erneut anstößt. Graph
[202 Accepted](https://learn.microsoft.com/en-us/graph/api/user-sendmail?view=graph-rest-1.0)
bestätigt die Annahme durch Microsoft, nicht die Zustellung beim Empfänger.

## Inbetriebnahme

1. Datenbank und aktuelle Dienst-/Frontendkonfiguration sichern. Migration
   `055_service_desk_portal.sql` nach `051_service_desk.sql` anwenden, bevor die
   neue API startet. Der native Upgradebefehl und frische Compose-Installationen
   enthalten die Migration. Bei separater DB-Rolle SELECT/INSERT/UPDATE/DELETE
   auf den neuen Tabellen und USAGE/SELECT auf deren Sequenzen gewähren; DELETE
   ist für den Verbrauch/Widerruf von Portal-Token nötig. Die bisherigen Rechte
   auf Ticket- und Kommentartabelle bleiben erforderlich.
2. Microsoft-App mit eingeschränkten Mailrechten einrichten und die tatsächliche
   Supportadresse in der Serverkonfiguration hinterlegen. `SERVICE_DESK_PORTAL_URL`
   auf `https://portal.q-dt.de` setzen. Secret-Datei außerhalb des Repositories
   installieren. Den Portalhost bei Cross-Origin-Betrieb in CORS aufnehmen.
3. Für die bestehende isolierte Produktion `go build -o service-desk-api ./cmd/service-desk`
   aus `api/go` bauen und den dedizierten Dienst aktualisieren. Dieser startet
   seinen Mailworker bei vollständiger Konfiguration. Alternativ startet die
   Haupt-API den Worker mit der vorhandenen Background-Worker-Freigabe und
   Mailkonfiguration. **Genau einen der beiden Wege aktivieren.** Der optionale
   Compose-Overlay `compose.service-desk.yaml` bindet die Secret-Datei ein;
   dessen Standardprofil benötigt die übrige vorhandene Stackkonfiguration.
4. Im Web-Repository `tacticalrmm-web` den internen Service Desk mit
   `vite build --config vite.service-desk.config.mjs` bauen. Der bestehende
   Standalone-Build benötigt weiterhin das in seiner HTML-Datei referenzierte
   Basisstylesheet des bestehenden RMM-Releases. Zusätzlich das unabhängige
   Kundenportal mit `vite build --config vite.portal.config.mjs` bauen.
   Das Portal liegt unter `/tmp/qdt-customer-portal-web` und hat keine Abhängigkeit
   von RMM-Anmeldeseite, RMM-Token oder dem alten Basisstylesheet.
5. Portal-Build in ein eigenes Webroot übernehmen. DNS und TLS-Zertifikat für
   `portal.q-dt.de` einrichten. Das Beispiel
   `nginx-customer-portal.conf.example` veröffentlicht dort nur die Portal-API,
   überschreibt fremde Forwarding-Header und nutzt denselben Origin für Cookies
   und API. In diesem Beispiel zeigt das Backend auf den bestehenden isolierten
   Dienst `127.0.0.1:18085`; beim Compose-Weg den passenden internen API-Upstream
   verwenden. Konfiguration mit `nginx -t` prüfen und kontrolliert umschalten.
6. Zunächst einen ausdrücklich freigegebenen Testkontakt verwenden. Einmallink,
   zweite Person derselben Firma, fremde Firma, interne Notiz, Eingangsmail,
   Antwortzuordnung, Eingangsbestätigung und Antwortversand am echten Postfach
   abnehmen. Erst danach Kundenkontakte freischalten.

Ein abgelaufener/verworfener Graph-Cursor wird bewusst nicht automatisch gelöscht.
Zur Wiederaufnahme Worker stoppen, Checkpoint sichern und ausschließlich `cursor`
für das betroffene Postfach leeren; `started_at` erhalten. Der nächste vollständige
Inbox-Durchlauf verwendet die vorhandene Duplikaterkennung. Nachrichten, die vor
dem Abruf aus dem Posteingang entfernt wurden, können darüber nicht rekonstruiert
werden. Das Supportpostfach bis zur erfolgreichen Übernahme unverändert lassen.

Rollback: vorherigen Dienst und interne UI wiederherstellen, Portalhost sperren,
Mailworker stoppen. Die zusätzlichen Tabellen und Spalten mit Kundeninhalten
behalten. Keine weiteren Benachrichtigungen aus einer unkontrollierten Warteschlange
versenden.

## Prüfung und Grenzen

Backend: `TRMM_SERVICE_DESK_TEST_DSN=<isolierte PostgreSQL-DSN> go test -race
./internal/httpapi ./internal/servicemail -run '^(TestService|TestIsolatedService|TestGraph)'`.
Der PostgreSQL-Test baut ein eigenes Schema auf und rollt sämtliche Testdaten zurück.
Zusätzlich Upgrade-/Compose-Verträge prüfen. Web: `node --test tests/serviceDesk.test.mjs
tests/portal.test.mjs` und beide getrennten Vite-Builds.

Die automatisierten Tests nutzen einen simulierten Graph-Transport; sie ersetzen
keine Microsoft-Tenant-Freigabe oder echte Zustellprüfung. Noch nicht enthalten:
Portal-Dateiuploads/Anhangdownload, freie Selbstregistrierung, automatische
Zuordnung unbekannter Absender und automatische Wiederholung unklarer Sendungen.
