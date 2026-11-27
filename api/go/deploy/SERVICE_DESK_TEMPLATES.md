# Antwortvorlagen und Ticketbearbeitung · 29.10.2026

**Produktiv auf https://rmm.q-dt.de/tickets.** Release
`qdt-service-desk-20261029-templates`. Der zuvor blockierte SSH-Zugang war wieder
verfügbar. Der separate Service Desk und dessen Weboberfläche wurden aktualisiert.

## Neue Funktionen

- Antwortvorlagen pro Standort, getrennt für interne Notizen und Kundenantworten.
  Suche, Vorschau, Anlegen und Bearbeiten direkt im Antwortfeld. Eine Vorlage
  ergänzt den aktuellen Entwurf mit einem Absatz; sie überschreibt keinen Text,
  ändert keinen Modus und speichert/versendet keine Nachricht automatisch.
- Vorschau und bewusste Einfügung orientieren sich am manuellen Ablauf der
  [Zendesk-Makros](https://support.zendesk.com/hc/en-us/articles/4408887656602-Using-macros-to-update-tickets).
  Dies sind Textvorlagen, keine automatischen Ticketaktionen.
- Verlaufsfilter für alle Beiträge, Kundenantworten oder interne Notizen. Die
  ursprüngliche Beschreibung bleibt als Kontext sichtbar. Die bestehende Grenze
  der neuesten 200 Kommentare bleibt unverändert.
- Vorheriges/nächstes Ticket innerhalb der aktuell geladenen, gefilterten Seite.
  Entwürfe werden geschützt. Kein automatisches Speichern, keine Navigation über
  die Seitengrenze und kein Verlassen des aktuellen Kunden-/Gerätefilters.
- Ungespeicherte Vorlagen sperren Moduswechsel, Ticketdetailbearbeitung und
  Nachrichtenspeicherung; Navigation/Neuladen schützt auch diese Entwürfe.

## Datenmodell, API und Rechte

Migration 060 erweitert die bestehenden `go_service_record`-Datensätze um den Typ
`templates` und das Feld `template_public`. Die vorhandene Standort-Zuordnung,
Berechtigungsprüfung, Auditierung, Transaktionen und Versionskonflikte werden
wiederverwendet. Bestehende Ticket-/Artikeltypen bleiben unverändert.

- `GET /service_desk/templates/?site=<id>&mode=internal|public&search=<text>&page=1`
- `POST /service_desk/templates/`
- `GET /service_desk/templates/<id>/?site=<id>`
- `PUT /service_desk/templates/<id>/` mit `expected_version`

Felder: `site_id`, `title`, `body`, optional `category`, `template_public`.
Der aktuelle generische Service-Desk-Schreibvertrag erwartet außerdem `status=open`
und `priority=normal`; für Vorlagen werden diese normalisiert. Der Text ist auf
10.000 Zeichen begrenzt. Name max. 200, Kategorie max. 80 Zeichen. Ein bestehender
Standort lässt sich nicht wechseln. Es gibt keine Löschfunktion in der Oberfläche.

Lesen benötigt `can_list_sites` oder `can_manage_sites`, Änderungen
`can_manage_sites`. Bestehende Kunden-/Standortrollen gelten in allen Abfragen.
Installer- und Agentenkonten werden abgewiesen. Vorlagen erhalten keine
Portalfreigabe, keinen Empfänger und keine Geräte-/Bearbeiterzuordnung. Der
öffentliche Vorlagentyp bedeutet nur „für einen Kundenantwort-Entwurf geeignet“.
Vorlagen erscheinen niemals als Kundentickets und erzeugen keinen Mailauftrag.
Auch im Frontend werden Standort und Beitragsmodus vor einer Einfügung erneut geprüft.

## Prüfung

- 40 Frontendtests bestanden: bestehende Portal-/Tickettests, Vorschau und
  Einfügung ohne Versand, Standort-/Modusgrenzen, Entwurfserhaltung bei 409,
  verspätete Antworten nach Standortwechsel, Verlaufsfilter und Ticketnavigation.
- PostgreSQL 18 mit Race Detector: Migration 060 wiederholt, auch nach Anlage
  von Vorlagen; CRUD, Normalisierung, Rollen, Standortgrenzen, Versionskonflikte,
  Ausschluss aus Ticket-/Artikelrouten und keine Outbound-Nachrichten.
- `go test ./cmd/upgrade-database`, `go vet ./cmd/service-desk`, isolierter
  Linux-amd64-Build, kompletter RMM-Build mit TypeScript und separater Ticketbuild
  bestanden. Vorhandene Vite-Chunkgrößenwarnungen bleiben.
- Lokaler Browser: Vorlagen anlegen, bearbeiten, Vorschau, an Entwurf anhängen,
  explizit speichern; Filter und Vor/Zurück mit zwei Tickets. 390 CSS-Pixel ohne
  horizontale Überbreite, keine beobachteten Browser-Konsolenfehler.

## Live-Rollout und Abnahme

- Migrationen 059 und 060 produktiv angewandt, jeweils unter Transaktion,
  `lock_timeout=5s` und `statement_timeout=60s`.
- Sicherung `/var/backups/qdt-service-desk-20261029-templates/`: vorheriges
  Service-Desk-Binary und Frontendkonfiguration, geschützte Einstellungen, frischer
  Service-Desk-Tabellendump (49.676 Bytes, Archiv-Inhalt lesbar geprüft), Baseline,
  Browsernachweis und `acceptance.json`. Kein vollständiger Restore-Test.
- Neues Binary `/opt/rmm-go-trial/service-desk-api`, SHA-256
  `64e773ee68cb144cb5784897131ee1b2b233bc162008369141c23f6734c7c8c1`.
- Neuer Webroot `/var/www/rmm/releases/qdt-service-desk-20261029-templates`, aus
  dem zuvor aktiven Release kopiert. Nur dedizierte Ticketentry/-assets ergänzt;
  Runtime-`env-config.js` und `theme-init.js` übernommen. Alle übrigen Frontenddateien
  wurden per Prüfsumme erhalten.
- Haupt-API und Installer-Binary/PIDs, API-/Portal-/Caddy-Konfiguration und
  Einstellungsdatei blieben gemäß Prüfsummen unverändert. Nur
  `rmm-service-desk.service` neu gestartet und Nginx neu geladen.
- Dienstgesundheit und öffentliche Asset-Prüfsummen bestehen; anonyme API 401,
  Staff-Vorlagen unter der Portal-Domain 404; Kundenportal weiterhin erreichbar.
- Authentifizierte Abnahme über die vorhandene Knox-Browser-Sitzung, ohne neue
  Zugangsdaten: temporäres internes Ticket #6 und Vorlage #7 ausschließlich unter
  `#Test-QDT / Clients` (Standort 63). Anlage, Vorlagenbearbeitung auf Version 2,
  Einfügung nur im Entwurf, Neuladen sowie Kontext-/Detail-/Vorlagenabfragen bestanden.
- Beide eigenen Testeinträge nach Prüfung von ID, Standort, Titel, Autor, Inhalt,
  Version und fehlenden Verknüpfungen gesichert und atomar entfernt. Keine Kommentare,
  Inbound- oder Outbound-Nachrichten erzeugt. Auditverlauf blieb erhalten.
- Automatischer 15-Minuten-Rollback war während des Wechsels aktiv. Nach Abnahme
  aufgehoben; Marker `VERIFIED` liegt im Backupverzeichnis. Wiederholbare Prüfung:
  `python3 /var/tmp/qdt-service-desk-20261029-templates/rollout.py verify`.
- Rückweg bei unverändertem Release: derselbe Prüfer mit `rollback` stellt altes
  Binary und Frontendkonfiguration her. Additive Spalten und Benutzerdaten bleiben
  erhalten; bei extern geänderten Artefakten verweigert er ein blindes Überschreiben.

Artefakte lokal `/tmp/qdt-service-desk-20261029-templates.tar.gz`, remote gleichnamig
unter `/var/tmp/`. Quellen liegen in beiden Projekt-Checkouts. Der vollständige
RMM-Prüfbuild wurde bewusst nicht als Ganzes veröffentlicht: die zuvor vorbereiteten
neuen Register/Kontextmenüs der RMM-Hauptansicht benötigen weiterhin einen gesondert
geprüften RMM-Release. Auf der separaten Ticketseite sind Workflow, Kontextfunktionen,
Bedienungsüberarbeitung und die hier beschriebenen Funktionen live.

Nachweise in `output/service-desk/`: `templates-desktop-20261029.png` und
`templates-mobile-20261029.png` (lokale Beispieldaten),
`templates-live-acceptance-20261029.png` (temporäre echte Testeinträge, danach entfernt),
`templates-live-clean-20261029.png` (bereinigter Stand).

Keine vollständigen Zendesk-Makros mit Status-/Zuweisungsaktionen, keine dynamischen
Platzhalter, SLA-Eskalationen, Rich Text, Anhänge oder Vorlagenarchivierung. Echte
Microsoft-365-Zustellung bleibt bis zur Einrichtung deaktiviert und ungeprüft.
