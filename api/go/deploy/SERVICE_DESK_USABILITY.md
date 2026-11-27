# Ticket-Bedienung nach Zendesk-Vorbild · 29.10.2026

Status: seit Release `qdt-service-desk-20261029-templates` auf der separaten Ticketseite produktiv veröffentlicht; siehe [Live-Abnahme](SERVICE_DESK_TEMPLATES.md).

Historischer Vorbereitungsstand des UI-Schritts:
Der bekannte Produktionszugang ist weiterhin ungeklärt; in diesem Schritt wurde
keine Änderung an Produktion oder an API-/Datenbankschnittstellen vorgenommen.

## Referenz und konkrete Verbesserungen

Das öffentliche Beispielbild aus der offiziellen Zendesk-Dokumentation wurde
visuell geprüft:
https://support.zendesk.com/hc/en-us/articles/4408821259930-About-the-Zendesk-Agent-Workspace
https://zen-marketing-documentation.s3.amazonaws.com/docs/en/uc_sample_ticket_mce.png

Orientierung: Gespräch im Mittelpunkt, getrennte Ticketinformationen und eine
deutlich erkennbare Unterscheidung zwischen Kundenantworten und internen Notizen.
Eigene RMM-Farben, bestehende Komponenten und Berechtigungen bleiben erhalten.

- Kompakter Kopf mit Hauptaktion „Neues Ticket“. Portal-/E-Mail-Verwaltung erscheint
  erst über „Portal & E-Mail“, ist dann unmittelbar aufgeklappt erreichbar.
- Suche und Kunde/Standort bleiben sichtbar. Zusätzliche Filter sind einklappbar,
  zeigen die Anzahl gesetzter Zusatzfilter und lassen sich zurücksetzen.
- Ticketliste mit Ansichtstitel und Anzahl angezeigter Einträge; bestehende
  Zuweisungs-, Prioritäts-, Fälligkeits- und Schlagwortinformationen bleiben erhalten.
- Ticketdetails sind einklappbar, aktueller Status und Bearbeiter bleiben im
  Zusammenfassungstext sichtbar. Verknüpfungen zu RMM und Direktlink bleiben vorhanden.
- Beschreibung und Beiträge stehen in einem begrenzten, per Tastatur erreichbaren
  Verlaufsbereich. Die API liefert weiter die neuesten 200 Kommentare, die UI zeigt
  diese von alt nach neu. Nach Öffnen oder neuer Antwort wird der neueste Teil gezeigt.
- Antwortfeld unter dem Verlauf, mit expliziten Schaltern „Interne Notiz“ und
  „Kundenantwort“. Notizen sind zusätzlich farblich markiert und beschriftet.
- Beide Modi haben getrennte, nur im Arbeitsspeicher gehaltene Entwürfe. Ein
  Moduswechsel kopiert keine interne Notiz in eine Kundenantwort. Nach erfolgreichem
  Speichern wird nur der gesendete Entwurf gelöscht; der andere bleibt erhalten.
  Fehlgeschlagene Anfragen erhalten beide Entwürfe.
- Kundenantworten sind im UI bei rein internen Tickets gesperrt. Der Hilfetext zeigt
  den Weg über „Bearbeiten“ zur Portalfreigabe. Öffentliche Antworten benennen ihre
  Sichtbarkeit für die gesamte Firma und ggf. fehlenden E-Mail-Versand/Empfänger.
- Ungespeicherte, auch im anderen Modus verborgene Entwürfe werden bei Routerwechseln
  und vor vollständiger Seitennavigation/Neuladen geschützt. Keine Entwurfsspeicherung
  in Local Storage oder Übertragung durch bloßes Umschalten.
- Neues Ticket benötigt zunächst Titel, Standort und Beschreibung. Weitere Angaben
  sind optional aufklappbar; beim Bearbeiten bestehender Tickets sind sie geöffnet.
- Speichermeldungen werden beim Öffnen eines anderen Tickets entfernt.

## Verifikation

31 Frontendtests bestanden, einschließlich neuer Tests für getrennte Entwürfe,
Schutz vor Veröffentlichung interner Texte, Fehlererhaltung, chronologischen Verlauf
und vollständige Seitennavigation. Bestehende Portal- und RMM-Kontexttests bestehen.
Vollständiger RMM-Build mit TypeScript-Check und dedizierter Service-Desk-Build bestanden.
Vite meldet die vorhandenen Chunkgrößenwarnungen, keine Buildfehler.

Browserabnahme mit tatsächlicher Vue-Komponente und klar gekennzeichneten lokalen
Beispieldaten: Filter auf-/zuklappen, Portalverwaltung erreichen, Moduswechsel und
Wiederherstellung beider Entwürfe, Kundenantwort speichern und internen Entwurf
behalten; vereinfachte Ticketanlage auf Mobilgröße speichern. Interne Tickets zeigen
den Kundenantwortmodus gesperrt. Keine Konsolenfehler beobachtet.

Verlauf und Neuanlage bei 390 CSS-Pixeln ohne horizontale Überbreite. Keine Prüfung
auf physischen Mobilgeräten. Die Datenbank-/Mail-API wurde nicht verändert und in
diesem UI-Schritt nicht erneut gegen PostgreSQL getestet.

Nachweise:
- `output/service-desk/friendly-workspace-desktop-20261029.png`
- `output/service-desk/friendly-workspace-mobile-20261029.png`

Für eine spätere Veröffentlichung müssen normaler RMM-Build und dedizierter
Service-Desk-Build abgestimmt übernommen werden; siehe
[SERVICE_DESK_RMM_INTEGRATION.md](SERVICE_DESK_RMM_INTEGRATION.md). Der geteilte Checkout
enthält unabhängige Änderungen und darf nicht ungeprüft komplett veröffentlicht werden.
Der lokale Kandidat für diesen UI-Schritt liegt unter
`/tmp/qdt-service-desk-friendly-ui-20261029.tar.gz`; er enthält Quellen, Tests,
dedizierten Webbuild und SHA-256-Manifest. Er ersetzt kein vollständiges RMM-Release.

Rich Text, Anhänge, Mehrfach-Tickettabs und kombiniertes Speichern von Antwort und
Ticketstatus wurden nicht hinzugefügt. Echte Microsoft-365-Zustellung bleibt offen.
