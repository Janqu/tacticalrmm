# Eigene Ticket-Einstellungen und WhatsApp · 29.10.2026

**Live und verifiziert:** `qdt-service-desk-20261029-channels-settings`.

Folgerelease: `qdt-service-desk-20261029-providers` ergänzt Telegram und Twilio
WhatsApp. Einrichtung und Abnahme stehen in [SERVICE_DESK_PROVIDERS.md](SERVICE_DESK_PROVIDERS.md).

## Oberfläche

Die Ticketübersicht enthält nur einen Link **Ticket-Einstellungen**. Sie mountet
keine Verwaltungsmaske mehr. Die eigene authentifizierte Seite
`https://rmm.q-dt.de/tickets/settings` enthält:

- **Posteingang:** Postfachübersicht, offene Zuordnungen, Versandprüfung,
  Suche nach Absender/Betreff/Inhalt, Postfachfilter und 25 Einträge pro Seite.
- **Portalzugänge:** bestehende Firmenzuordnung und Freischaltung von Kontakten.
- **Einrichtung:** Portaladresse und Microsoft-365-Zugang einschließlich weiterer
  Inboxen, ohne dass diese Formulare den Posteingang überlagern.
- **WhatsApp:** eigene Konfiguration, Webhook-Adresse und offene WhatsApp-Anfragen.

Bereits geöffnete Formulare bleiben beim Wechsel der Bereiche gemountet.
Ungespeicherte Konfiguration und Kontaktentwürfe schützen den Seitenwechsel;
WhatsApp-Antwortentwürfe schützen zusätzlich den Wechsel des ausgewählten Tickets.
Die eigene Seite verwendet die gemeinsame RMM-Navigation und Darstellung.

## E-Mail-Triage

`GET /service_desk/mail/` unterstützt `search`, `mailbox` und `page`, liefert
`pending_count` (gesamt), `pending_total` (gefiltert) und `has_more`.
Suchbegriffe sind auf 200 Zeichen begrenzt; Mailadressen und Seiten werden validiert.
Veraltete Browserantworten können ein neueres Suchergebnis nicht ersetzen.

`POST /service_desk/mail/:id/import/` mit `{ "site_id": 123 }` übernimmt eine
offene E-Mail einmalig als **internes** Ticket. Der Standort wird serverseitig
geprüft. Zeilensperre, Datenbanktransaktion und Zustandsprüfung verhindern eine
doppelte Verarbeitung oder eine Konkurrenz mit dem automatischen Mailimport.
Quelle und Anhängehinweis werden im Tickettext festgehalten.

Diese manuelle Zuordnung legt weder einen Portalzugang noch eine ausgehende
E-Mail an. Für die dauerhafte automatische Absenderzuordnung bleibt die bewusste
Freischaltung unter „Portalzugänge“ zuständig. Bei Konflikten bleibt die
Standortauswahl erhalten; eine erfolgreiche Übernahme bietet den Ticket-Direktlink.

## WhatsApp Business Platform

Eingesetzt wird die offizielle Meta Cloud API. Der Dienst ist nach Auslieferung
**deaktiviert** und benötigt eine eingerichtete Geschäftsnummer sowie passende
Meta-Zugangsdaten. Die Einrichtung bei Meta wurde nicht stellvertretend
durchgeführt. Es wurden keine echten WhatsApp-Nachrichten gesendet.

Administrativ einstellbar unter „WhatsApp“:

- Kanal aktivieren/deaktivieren.
- Telefonnummer-ID und die in der Meta-App verwendete Graph-API-Version.
- Systembenutzer-Zugriffstoken (`whatsapp_business_messaging`).
- App-Secret zur Signaturprüfung und ein eigener Verify-Token mit mindestens
  16 Zeichen für die Webhook-Verifizierung.

Die Werte liegen im vorhandenen privaten serverseitigen Settings-Dokument unter
`whatsapp`. Die Oberfläche erhält nur Metadaten und Secret-vorhanden-Flags.
Leere Secretfelder erhalten gespeicherte Werte; explizites Entfernen aller
WhatsApp-Zugangsdaten erfordert einen deaktivierten Kanal. Microsoft-365- und
Portalwerte bleiben bei einer WhatsApp-Änderung erhalten und umgekehrt. Alle
Änderungen benutzen die gemeinsame Versionsprüfung und atomare Dateispeicherung.

Webhook: `https://api.q-dt.de/service_desk/whatsapp/webhook/`.
Bei Meta dieselbe Verify-Token-Zeichenfolge hinterlegen und `messages` abonnieren.
Der Endpunkt erfüllt die GET-Challenge und prüft bei POST die HMAC-SHA256-Signatur
über den unveränderten Request-Body (`X-Hub-Signature-256`). Ungültige Signaturen,
fremde Telefonnummer-IDs, ungültige Absender/Zeitstempel und übergroße Inhalte
werden abgefangen. Maximaler Request-Body: 512 KiB.

Die Provider-Nachrichten-ID ist eindeutig; wiederholte Webhooks erzeugen keine
doppelten Einträge. Unbekannte Anfragen bleiben zunächst ohne Ticketzuordnung.
Ein Administrator kann sie einem Kundenstandort als internes Ticket zuordnen.
Danach werden weitere Nachrichten derselben Nummer an dieselbe Geschäftsnummer
innerhalb von 24 Stunden als interne Beiträge dem bestehenden Ticket zugeordnet.
Spätere oder außerhalb dieses Zusammenhangs eintreffende Anfragen warten erneut
auf eine bewusste Zuordnung. Eine Kundennachricht kann ein geschlossenes Ticket
wieder öffnen. Portalrechte oder automatischer E-Mail-Versand entstehen dabei nicht.

Am zugeordneten Ticket erscheint eine eigene WhatsApp-Unterhaltung mit bewusster
Antwortaktion. Empfänger werden aus dem gespeicherten Eingang ermittelt, nicht
vom Antwortformular frei vorgegeben. Ticket-/Standortrechte gelten auch für den
Verlauf und das Antworten. Freie Textantworten werden serverseitig auf 4096 Zeichen
und das 24-Stunden-Fenster nach der letzten Kundennachricht begrenzt.

Jeder Sendeversuch hat eine eindeutige, gespeicherte Request-ID. Wiederholungen
derselben Anfrage versenden nicht erneut. Ein nicht bestätigtes Ergebnis bleibt
zur Prüfung gespeichert; es gibt keinen automatischen Neuversand. „Von Meta
angenommen“ bestätigt die API-Annahme, keine Zustellung oder Lesebestätigung.
Ein-/Zuordnungen und angeforderte Antworten werden ohne Nachrichtentext im
Auditprotokoll erfasst.

### Enthaltene Grenzen

Es ist zunächst eine WhatsApp-Geschäftsnummer pro Installation vorgesehen.
Unterstützt werden Textnachrichten und Textantworten. Medien und andere
Nachrichtentypen werden als Hinweis erfasst; Medien werden nicht heruntergeladen.
Vorlagen außerhalb des Servicefensters und Zustell-/Lesestatusverarbeitung sind
nicht enthalten. Bei unklarem Versand kann ein Mitarbeiter den Verlauf prüfen;
ein neuer oder veränderter Entwurf ist eine neue bewusste Sendeaktion.

## API

Unter `/service_desk/whatsapp/`:

- `GET|PUT settings/`: vollständig privilegierte Mitarbeiter; GET liefert keine Secrets.
- `GET inbox/`: die neuesten 100 offenen Eingänge, `has_more` für weitere Einträge.
- `POST inbox/:id/import/`: interne Ticketanlage mit `site_id`.
- `GET tickets/:id/`: berechtigter Ticketverlauf, Antwortfenster und Schreibmöglichkeit.
- `POST tickets/:id/reply/`: `{ "body": "...", "request_id": "..." }`,
  Ticket-Schreibrecht und serverseitige Fensterprüfung erforderlich.
- `GET|POST webhook/`: Provider-Verifizierung bzw. signierter Empfang.

Installer- und Agentenkonten können die Verwaltung nicht verwenden. Die
Kundenportal-Domain leitet diese administrativen Endpunkte nicht weiter.
Alle Provideraufrufe bleiben auf `graph.facebook.com` beschränkt; HTTP-Redirects
werden nicht verfolgt und Providerfehler nicht an die Oberfläche durchgereicht.

## Abnahme

- 53 Frontendtests bestanden: getrennte Route, Formularkonflikte, Suchantworten,
  interne E-Mail-Triage, WhatsApp-Request-ID/Entwurfserhalt, Secret-Löschung im
  Browser nach erfolgreichem Speichern und Navigationsschutz.
- PostgreSQL 18 mit Go Race Detector: idempotente Migration 061, Firmen-/Ticketrechte,
  manuelle Triage ohne Portal-/Versandnebenwirkungen, Signaturen, Telefon-ID-Scope,
  Webhook-Deduplizierung, Folgennachrichten, eindeutiger Versand, Fehler ohne
  Neuversand und gesperrtes Antwortfenster.
- `go vet`, Linux-amd64-Service-Desk-Build, vollständiger RMM-TypeScript-/Webbuild
  und abschließender isolierter Service-Desk-Webbuild erfolgreich.
- Browser lokal: Einstellungsseite, Bereichswechsel ohne Verlust von Eingaben,
  E-Mail-/WhatsApp-Übernahme und WhatsApp-Antwort mit ausdrücklich lokalen Beispielen.
  Die interaktive Prüfung eines Verwerfen-Dialogs blockierte einen alten Tab;
  der Entwurfsschutz wurde automatisiert geprüft und die weitere Abnahme in
  einem frischen Tab durchgeführt. Kein erfolgreicher Dialogabbruch behauptet.
- Browser live mit vorhandener Anmeldung: Ticketübersicht ohne eingeblendete
  Verwaltung, eigener Einstellungslink, alle Verwaltungsbereiche und passende
  HTTPS-Webhook-Adresse. Keine beobachteten Fehler/Warnungen im neuen Live-Tab.
  Keine echten Kanalzugänge gespeichert, keine Live-Anfragen oder Nachrichten erzeugt.
- Kein echter Meta- oder Microsoft-Tenant-Test ohne eingerichtete Zugangsdaten.
  Keine neue Prüfung auf physischen Mobilgeräten.

## Rollout und Rückfall

Migration `061_service_desk_whatsapp.sql` ergänzt
`go_service_whatsapp_message`. Der normale Upgrade-Befehl führt sie ebenfalls auf.
Das isolierte Rollout-Skript erteilt dem vorhandenen API-Datenbankkonto Rechte auf
diese Tabelle und ihre Sequenz. Haupt- und Installer-API bleiben unverändert.

Der aktive Webroot ist
`/var/www/rmm/releases/qdt-service-desk-20261029-channels-settings`.
Alle Hauptanwendungsdateien wurden bytegleich aus dem vorherigen Release übernommen.
Nur die separate Service-Desk-Auslieferung, der neue exakte UI-Pfad und der
Service-Desk-Binary wurden ersetzt. Der vollständige geteilte Frontend-Checkout
wurde nicht als Produktivrelease veröffentlicht.

Nginx hat einen exakten Pfad für `/tickets/settings` und einen eigenen
Webhook-Proxy ohne Accesslog. Caddy behält seine Zugriffsprotokollierung bei und
redigiert gezielt den Queryparameter `hub.verify_token`; das wurde mit einem
harmlosen Probe-Token im tatsächlichen Zugriffslog geprüft. TLS-/Routingverhalten
und sonstige Einstellungen wurden nicht geändert.

Skript: [service_desk_channels_rollout.py](service_desk_channels_rollout.py).
Serverpaket: `/var/tmp/qdt-service-desk-20261029-channels-settings`.
Backup: `/var/backups/qdt-service-desk-20261029-channels-settings`.
Das Backup enthält vorherigen Binary, Proxy-/Frontendkonfiguration, private
Settings und einen verifizierten Dump der Service-Desk-Tabellen. Der Rollback-Timer
wurde nach erfolgreicher Live-Abnahme gestoppt (`VERIFIED`). Manueller Rückfall
mit Aktion `rollback` erhält Settings, neue Daten und die additive Tabelle und
verweigert das Überschreiben fremder Änderungen.

Nachweise im Backend-Projekt unter `output/service-desk/`:
`ticket-settings-live-20261029.png`, `whatsapp-settings-live-20261029.png`,
`service-channels-live-acceptance-20261029.json`. Auf dem Server liegt zusätzlich
`proxy-log-redaction.json` im Backupverzeichnis.

Referenzen:
[Meta-Beispiele: Webhook-Signaturen](https://github.com/fbsamples/whatsapp-api-examples/blob/main/template-for-ecommerce-js/routes/incomingWebhook.js),
[Meta-Beispiele: Nachrichtenversand](https://github.com/fbsamples/whatsapp-api-examples/blob/main/chatbot-amazon-lex-lambda-js/hello-world/messageHelper.js),
[Caddy Query-Redaktion](https://caddyserver.com/docs/caddyfile/directives/log#query).
