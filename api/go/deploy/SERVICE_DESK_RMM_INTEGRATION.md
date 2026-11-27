# Tickets im RMM · 29.10.2026

**Status: teilweise live.** Kontext-API und Kontextnutzung der separaten Ticketseite sind seit `qdt-service-desk-20261029-templates` produktiv. Die neuen Register/Kontextmenüs der RMM-Hauptansicht sind weiter lokal vorbereitet und benötigen einen eigenen geprüften RMM-Release; siehe [Live-Abnahme](SERVICE_DESK_TEMPLATES.md).

Seit `qdt-service-desk-20261029-inboxes` sind außerdem direkte Hauptnavigation
„Tickets“/„Dokumentation“, die angeglichene Service-Desk-Oberfläche und die
konfigurierbare Verwaltung mehrerer Microsoft-365-Inboxen live.
Siehe [Einrichtung, Grenzen und Rollout](SERVICE_DESK_INBOXES.md).

Historischer Vorbereitungsstand: Der bestehende SSH-Zugang
über den Sprungserver ist weiterhin nicht verfügbar. Ein erneuter lesender
Verbindungsversuch in diesem Arbeitsschritt scheiterte vor der Anmeldung am Ziel.
An Produktion wurde nichts geändert.

## Integrierte Arbeitsabläufe

- Gemeinsames RMM-Detailregister `SubTableTabs`: zusätzlicher Reiter „Tickets“ im
  Dashboard und in der vollständigen Agentenansicht. Bei ausgewähltem Agenten zeigt
  er dessen Tickets; ohne Agenten übernimmt er Kunde oder Standort aus dem Baum.
  Ohne Auswahl werden Tickets aller zugänglichen Kunden angezeigt.
- Ticketregister mit Zählern für offen, unzugewiesen und überfällig, bis zu fünf
  offenen Tickets (Priorität zuerst), Aktualisierung, vollständiger Ticketliste
  und Neuanlage. Die Neuanlage wird nur mit Ticket-Schreibrecht angeboten.
- Kontextmenüs im Kunden-/Standortbaum und beim Agenten: „Tickets anzeigen“.
- Inventar-Geräteakte: Ticketreiter für verknüpfte RMM-Agenten. Reine manuelle oder
  SNMP-Geräte erhalten in diesem Schritt keine neue eigene Ticketzuordnung.
- Neuer Geräteticket-Entwurf übernimmt den tatsächlichen Standort und die interne
  Agenten-ID aus einer geprüften Serverantwort. Öffentliche RMM-Agentenreferenz
  und numerischer Ticket-Fremdschlüssel werden nicht verwechselt.
- Kundenbezogene Neuanlage bietet nur zugängliche Standorte dieses Kunden an.
- Ticketdetail mit Direktlink und Rückverknüpfung zum RMM-Gerät. Öffentliche
  Agentenreferenz und Hostname werden nur mit Agent-Leserechten ausgegeben.
- Ungültiger oder gesperrter Kontext führt zur Fehlermeldung, nicht zur ungefilterten
  Liste. Veraltete Antworten nach Auswahlwechsel werden verworfen. Vorhandene
  Entwurfs-/Versionskonfliktbehandlung und Portalgrenzen bleiben bestehen.

## API und URLs

`GET /service_desk/context/?client=<id>&site=<id>&agent=<öffentliche Referenz>`
benötigt mindestens einen der drei Filter. Kombinationen müssen zusammenpassen.
Kunden-/Standortrechte entsprechen den bestehenden RMM-Rollen; Geräte benötigen
zusätzlich `can_list_agents` oder `can_edit_agent`. Rückgabe:
`client_id`, `client_name`, `site_id`, `site_name`, `agent_pk`, `agent_ref`, `hostname`.
Ein reiner Kundenkontext wählt keinen beliebigen Standort vor (`site_id=0`).

Ticketlisten und Detailabfragen unterstützen zusätzlich `client` und `agent` zur
bestehenden Standortauswahl. Diese Filter gelten auch für die Zähler und werden
serverseitig mit dem vorhandenen Zugriffsscope kombiniert. Ticketlisten enthalten
zusätzlich `can_manage`; Ticketdetails enthalten das berechtigte `device` oder null.

Frontend-Einstiege:

- `/tickets?client=31`
- `/tickets?site=31`
- `/tickets?agent=<öffentliche Referenz>`
- `/tickets?agent=<öffentliche Referenz>&new=1`
- `/tickets?agent=<öffentliche Referenz>&ticket=102&view=all`

Numerische IDs, Einzelwerte, Ansichten und Aktionen werden vor Verwendung geprüft.
`ticket` und `new=1` sind nicht gleichzeitig erlaubt. Neue Query-Parameter ersetzen
keine API-Berechtigungsprüfung. Die Anlage erfolgt erst durch „Speichern“.

## Verifikation

- 25 Frontendtests bestanden: Ticket-/Portalregressionen, Kontextvalidierung,
  Vorbelegung einschließlich Standort-Watcher, Direktlinks, fehlerhafter Kontext
  ohne breiten Fallback und Antwortreihenfolge beim Gerätewechsel. Alle sechs
  geänderten RMM-Einstiegskomponenten kompilieren.
- Vollständiger RMM-Build mit TypeScript-Check (`npm run build`) bestanden.
  Vite meldet seine vorhandene Chunkgrößenwarnung; keine Buildfehler.
- Dedizierter Service-Desk-Webbuild, Go-Linux-amd64-Binary und `go vet` erfolgreich.
- PostgreSQL 18: Kunden-/Standort-/Agentenfilter und Zähler, verknüpfte und unverknüpfte
  Tickets, unzugängliche Geräte, widersprüchliche Kontexte und Detail-Direktlinks.
  Ohne Agent-Leserecht bleiben Gerätedetails verborgen. Bestehende Mail-/Portaltests
  einschließlich Race Detector bestanden.
- Browser: tatsächliches `SubTableTabs`-Register, Client-Store, Ticketpanel und
  Ticket-Workspace mit explizit markierten lokalen Beispieldaten. Wechsel zwischen
  Kunde, Standort und zwei Geräten; korrekte Links/Zähler; vorausgefüllte Neuanlage
  und Speichern; erneutes Öffnen per Direktlink und Rückweg zum passenden Gerät.
- Ticketregister bei 390 px ohne horizontale Überbreite; keine beobachteten
  Browser-Konsolenfehler. Keine Prüfung auf physischen Mobilgeräten.
- Nachweise unter `output/service-desk/rmm-ticket-register-20261029.png`,
  `rmm-ticket-context-20261029.png`, `rmm-ticket-mobile-20261029.png`.

## Spätere Veröffentlichung

Die zuvor noch nicht veröffentlichte Migration 059 aus dem Workflow-Ausbau ist
Voraussetzung; diese Integration benötigt keine weitere Schemaänderung.

Es müssen **beide** Frontend-Einstiege passend aktualisiert werden: der normale
RMM-Build für Register/Inventar/Kontextmenüs und der separat ausgelieferte
Service-Desk-Build für `/tickets` und `/documentation`. Der API-Wechsel bleibt
auf `rmm-service-desk.service` und `/opt/rmm-go-trial/service-desk-api` begrenzt.
Haupt- und Installer-API werden nicht aus diesem Checkout neu veröffentlicht.

Der geteilte Checkout enthält weitere, unabhängige Änderungen. Der vollständige
lokale RMM-Build ist ein Prüfarbeitsstand und darf nicht ungeprüft als isolierter
Produktiv-Release ausgegeben werden. Vor Veröffentlichung die Ticketänderungen in
passenden RMM-Release übernehmen, Livezustand erneut prüfen, Backup und Rollback
vorbereiten und öffentliche/authentifizierte Abnahme durchführen. Vorgehen siehe
[SERVICE_DESK_WORKFLOW.md](SERVICE_DESK_WORKFLOW.md).

Lokales Kandidatenpaket: `/tmp/qdt-ticket-rmm-integration-20261029.tar.gz`.
Es enthält den isolierten Service-Desk-Binary/Webbuild, Migration 059, betroffene
Frontend-Quellen und Prüfsummen. Der komplette RMM-Prüfbuild bleibt separat unter
`/tmp/qdt-ticket-integration-rmm-web` und ist kein freigegebener Produktiv-Release.

Automatische Alarm-zu-Ticket-Erstellung, SLA-Eskalationen und Zuordnung zu manuellen
Inventargeräten sind nicht Teil dieses Schritts. Microsoft 365 bleibt bis zur
Einrichtung ohne echten Abruf-/Versandnachweis.
