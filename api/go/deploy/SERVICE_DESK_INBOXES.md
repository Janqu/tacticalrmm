# RMM-Navigation und Microsoft-365-Inboxen · 29.10.2026

**Aktueller Folgerelease:** Die Verwaltung liegt inzwischen auf der eigenen Seite
`/tickets/settings`; hinzugekommen sind E-Mail-Triage und WhatsApp.
Siehe [SERVICE_DESK_CHANNELS.md](SERVICE_DESK_CHANNELS.md). Die folgenden
Einrichtungswege beschreiben den vorherigen Inbox-Release.

**Live und abgenommen:** Release `qdt-service-desk-20261029-inboxes`.
Tickets und Dokumentation stehen in der RMM-Hauptnavigation. Die separate
Service-Desk-Auslieferung verwendet denselben Navigationsaufbau, das QDT-Logo,
den angemeldeten Kontonamen und die vorhandenen Farb-/Darstellungsoptionen.
`RmmNavigation.vue` ist die gemeinsame Quellkomponente für beide Einstiege.

## Einrichtung im Produkt

Als Administrator `/tickets` öffnen und **Portal & E-Mail** wählen. Die Verwaltung
öffnet sich unmittelbar. Einstellbar sind Portaladresse, Supportpostfach,
Tenant-ID, App-ID, Client-Secret sowie bis zu 19 zusätzliche Postfächer desselben
Tenants. Weitere Adressen stehen zeilenweise im Feld „Weitere
Microsoft-365-Postfächer“. Kommas und Semikolons werden ebenfalls akzeptiert.

Die zusätzliche Konfiguration wird als `inboxes: string[]` im vorhandenen privaten
Settings-Dokument gespeichert. Ein leeres Array entfernt zusätzliche Postfächer;
ein nicht mitgesendetes Feld erhält bestehende Einträge, damit ältere Oberflächen
diese nicht unbeabsichtigt löschen. Adressen werden normalisiert, validiert und
dedupliziert. Versionsprüfung, atomare Speicherung und Secret-Behandlung bleiben
erhalten. Das Secret wird niemals an die Oberfläche zurückgegeben.

Die Microsoft-App benötigt Anwendungszugriff zum Lesen der vorgesehenen
Postfächer und zum Senden über das Supportpostfach; vorgesehen sind `Mail.Read`
und `Mail.Send` mit Administratorzustimmung und einer entsprechenden Begrenzung
in Exchange. Es gibt keine automatische Enumeration aller Tenant-Benutzer oder
Postfächer. Die freigegebenen Adressen werden ausdrücklich eingetragen.

## Abruf und Verwaltung

- Jeder gespeicherte und aktivierte Eingang erhält einen eigenen Graph-Client,
  Abrufstand und Deduplizierungsschlüssel `(mailbox, message_id)`.
- Der vorhandene Worker verarbeitet zusätzlich konfigurierte Inboxen. Der
  30-Sekunden-Takt ist kein SLA; langsame Providerantworten und weitere Seiten
  können den tatsächlichen Abstand verlängern.
- **Verbindung prüfen** liest ausschließlich Metadaten des Posteingangs und zeigt
  Gesamtzahl und ungelesene Elemente. Keine Cursoränderung, kein Import/Versand.
- **Jetzt abrufen** liest eine Delta-Seite und verarbeitet zuordenbare Absender.
  Weitere Seiten folgen über den Worker. Der manuelle Endpunkt versendet selbst
  keine E-Mail; bei neuen Tickets erzeugte Bestätigungen können anschließend vom
  aktivierten Worker über das Supportpostfach versendet werden.
- Absender ohne explizite Firmenzuordnung bleiben in der administrativen
  Warteschlange. Der jeweilige Postfacheingang wird dort mit angezeigt.
- Antworten und Portal-Anmeldelinks verwenden weiterhin das Supportpostfach,
  nicht automatisch die jeweilige zusätzliche Inbox.

Administrativer Status: `GET /service_desk/mail/`. Er liefert die aktuell aktiven
Postfächer einschließlich des letzten erfolgreichen Abrufs; Graph-Cursor bleiben
verborgen. Aktionen: `POST /service_desk/mail/check/` und
`POST /service_desk/mail/sync/`, jeweils `{ "mailbox": "..." }`. Nur vollständig
privilegierte Mitarbeiter dürfen sie verwenden; Installer-/Agentenkonten sind
ausgeschlossen. Nicht konfigurierte Postfächer erreichen Microsoft nicht.
Die Aktionen sind begrenzt und geben keine Providerantworten oder Secrets weiter.

## Grenzen

Erfasst wird jeweils der Posteingang. Ältere Nachrichten vor dem ersten
Abrufstart werden nicht nachträglich als Tickets importiert. Anhänge bleiben im
Microsoft-Postfach. Mehrere Tenants, freie Ordnerauswahl, Archivimport und eine
vollständige Outlook-Mailoberfläche sind nicht enthalten.

Bei der Live-Abnahme waren Microsoft-Zugang und Postfächer noch nicht eingerichtet;
der Maildienst blieb deaktiviert. Ein echter Tenant-Abruf oder -Versand wurde
daher nicht behauptet und nicht durchgeführt.

## Abnahme und isolierter Rollout

- 44 Frontendtests einschließlich mehrerer Inboxen, Konflikterhalt und gezielter
  manueller Aktionen; vollständiger TypeScript-/RMM-Build und separater Webbuild.
- Go-Race-Tests gegen einen wegwerfbaren PostgreSQL-18-Container: bestehende
  Ticket-/Portalrechte, Import, Deduplizierung, getrennte Postfach-Cursor und
  Beibehaltung des Abrufstands bei Providerfehlern. `go vet` bestanden.
- Graph-Tests: Metadaten nur per GET am konfigurierten Postfach, Ablehnung
  ungültiger Antworten, kein Offenlegen von Providerfehlern.
- Browser lokal mit ausdrücklich markierten Beispieldaten: Verbindungsprüfung
  und manueller Abruf jeweils der ausgewählten zusätzlichen Inbox.
- Browser live mit bestehender Anmeldung: Geräteübersicht → Tickets,
  aktive Navigation, Dokumentation und neue Inbox-Einstellungen; keine
  Einstellungsänderung und keine Live-Nachrichten erzeugt. Keine beobachteten
  Konsolenfehler in der neuen Ticketseite.
- Die versuchte Viewport-Überschreibung im verbundenen Chrome wirkte nicht;
  eine erneute Prüfung bei 390 px wird daher nicht als erfolgreich ausgewiesen.

Die übrigen Änderungen des geteilten Frontend-Checkouts wurden nicht ausgerollt.
Der vorhandene Produktionsbuild wurde nur um zwei normale Navigationslinks im
bekannten Layout-Modul ergänzt; Baseline-Hash und genaue Einfügestelle werden
vorher geprüft. Alle weiteren Hauptanwendungsdateien sind unverändert nachgewiesen.
Der gemeinsame Quellcode enthält dieselben Links für zukünftige normale Builds.
Die früher vorbereiteten Geräte-Ticketregister und Kontextmenüs bleiben von
diesem schmalen Rollout getrennt; deren Produktionsstatus steht in
[SERVICE_DESK_RMM_INTEGRATION.md](SERVICE_DESK_RMM_INTEGRATION.md).

Das Skript [service_desk_ui_rollout.py](service_desk_ui_rollout.py) sichert Binary,
Frontend-Konfiguration, Settings und Service-Desk-Datenbanktabellen. Es schaltet
nur den Service-Desk-Dienst und den Webroot um. Haupt-/Installer-API, deren PIDs,
TLS-/API-/Portal-Konfiguration und alle weiteren Frontenddateien wurden geprüft.
Die aktive Settings-Datei blieb bytegleich; es gab keine Schemaänderung.

Serverpaket: `/var/tmp/qdt-service-desk-20261029-inboxes`.
Backup: `/var/backups/qdt-service-desk-20261029-inboxes`.
Abnahme `VERIFIED`; automatischer Rollback-Timer nach erfolgreicher Prüfung
gestoppt. Manueller Rollback mit dem Paket-Skript und Aktion `rollback` erhält
Settings und Nutzdaten und verweigert das Überschreiben fremder Binär-/Frontendänderungen.

Nachweise: `output/service-desk/rmm-inboxes-live-20261029.png`,
`rmm-inboxes-live-acceptance-20261029.json`,
`rmm-inboxes-local-actions-20261029.png` im Backend-Projekt.

Microsoft-Referenzen:
[Ordner-Metadaten](https://learn.microsoft.com/en-us/graph/api/resources/mailfolder?view=graph-rest-1.0),
[Delta-Abruf](https://learn.microsoft.com/en-us/graph/api/message-delta?view=graph-rest-1.0).
