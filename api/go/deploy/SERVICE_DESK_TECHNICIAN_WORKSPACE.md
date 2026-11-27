# Kompakte Technikeroberfläche und Schnellbearbeitung

## Bedienung

Die Ticketansicht verwendet zwei Spalten: eine verdichtete Warteschlange und die
Ticketbearbeitung. Die Ansichten mit Zählern stehen darüber. Status, Priorität,
Bearbeiter, Fälligkeit und gesamte Arbeitszeit sind am geöffneten Ticket sichtbar.
Weitere Ticketdaten bleiben aufklappbar. Navigation, Filter, Kanaleinstellungen
und Posteingang verwenden kleinere Abstände; auf Mobilgrößen bleiben die
Bedienelemente mindestens 44 CSS-Pixel hoch.

Der Schreibbereich liegt unter dem Verlauf. „Interne Notiz“ ist der Standard;
„Kundenantwort“ öffnet den vorhandenen ursprünglichen Antwortkanal. Beim Wechsel
bleiben beide Entwürfe erhalten. Die Zeit- und Statusauswahl zählt ebenfalls als
ungespeicherter Entwurf. „Ticketstand aktualisieren“ lädt bei Konflikten den
aktuellen Datensatz, ohne die Eingaben zu löschen.

„Standardvorlage“ fügt eine bestehende Standortvorlage in den Entwurf ein. Unter
„Antwortvorlagen“ können Techniker Vorlagen anlegen, bearbeiten, suchen und vorab
ansehen. Interne Vorlagen und Kundenantwortvorlagen sind getrennt. Der direkte
Auswahlschalter zeigt die ersten 50 Ergebnisse; weitere Vorlagen sind über die
bestehende Suche erreichbar. Einfügen allein sendet keine Nachricht. Auch bei
Messenger-Antworten werden Standort und Veröffentlichungstyp geprüft; außerhalb
des WhatsApp-Antwortfensters sind weiterhin freigegebene Anbietervorlagen nötig.

Für eine Schnellbearbeitung Vorlage einfügen oder Text schreiben, Minuten
eintragen, Status auswählen und einmal speichern bzw. senden. Null Minuten sind
möglich; maximal 1440 ganze Minuten je Vorgang. „Status beibehalten“ ändert den
Status nicht. Die Arbeitszeit wird je Beitrag und als Ticketsumme angezeigt.
Sie erscheint nicht im Kundenportal und wird nicht in den Antworttext eingefügt.

## API und Speicherung

Migration `068_service_desk_work_time.sql` ergänzt Minuten am Kommentar und
Minuten/Status an den bereits vorhandenen Kanalantworten. Sie ist wiederholbar,
enthält keine Löschoperation und ist für Compose-Neuinstallation sowie das
bestehende Upgrade-Werkzeug registriert. Im geteilten Checkout ist Nummer 067
durch die separate Kundenportal-Screenshot-Erweiterung belegt.

Kommentar- und Antwort-Endpunkte akzeptieren zusätzlich `minutes`, `status` und
`expected_version`. Bei Zeitbuchung oder Statusänderung ist eine positive
Ticketversion erforderlich. Die gesperrte Ticketzeile, Notiz/Antwortauftrag,
Zeitbuchung, Statusänderung und Audit werden in derselben Transaktion gespeichert.
Veraltete Versionen ergeben 409 ohne Teilbuchung. Vorhandene Aufrufe ohne diese
Felder bleiben kompatibel.

E-Mail-/Portalantworten behalten ihre Nachrichtenkennung und vergleichen auch
Minuten und Zielstatus beim Wiederholen. Messenger nehmen diese Werte in ihren
bestehenden Payload-Hash auf. Wiederholte identische Anforderungen buchen keine
zweite Zeit und senden nicht automatisch erneut. Arbeitsbuchung und Zielstatus
werden mit dem Versandauftrag gespeichert, auch wenn der externe Versand später
fehlschlägt oder unklar bleibt. Die Oberfläche nennt diese Grenze ausdrücklich;
ein geschlossener Status ist keine Zustellbestätigung.

`GET /service_desk/tickets/<id>/` liefert zusätzlich `total_minutes`; Kommentare
enthalten `minutes`, wenn größer null. Das Kundenportal verwendet eine explizite
Projektion ohne Zeitfelder.

## Verifikation und Release

Am 17.11.2026 geprüft:

- Service-Desk-/Graph-Tests gegen isoliertes PostgreSQL 18 mit `-race`, darunter
  Minuten-/Statusvalidierung, Versionskonflikte, Wiederholungen bei Telegram,
  E-Mail und Portal, Ticketsumme sowie Zeitdatenschutz im Kundenportal.
- 89 Frontendtests einschließlich Vorlageneinfügung, getrennten Entwürfen,
  Schnellbearbeitung und unbestätigtem Versand mit derselben Nachrichtenkennung.
- Vollständiger RMM-Webbuild mit TypeScript und dedizierter Service-Desk-Build;
  vorhandene Chunkgrößenwarnungen bleiben bestehen.
- Browser mit echten Vue-Komponenten und ausschließlich lokalen Beispieldaten:
  Vorlage, 15 Minuten und „Geschlossen“ in einem POST; paralleler öffentlicher
  Entwurf samt 10 Minuten und „Wartet“ blieb erhalten. Kopfzeile 56 statt 117 px,
  geprüfte Ticketzeile rund 120 statt 213 px bei 1440 px Fensterbreite.
- Ticketansicht und Einstellungen bei 390 CSS-Pixeln ohne horizontale Überbreite.
  Der Sass-Einstieg `App.vue` liefert nach Übernahme der Projektkonfiguration in
  die temporäre Vorschau HTTP 200 ohne Fehleroverlay.

Bei der lokalen Vorbereitung wurde keine echte Kundennachricht ausgeführt. Vor
Übernahme des neuen Backends zuerst Migration 068 anwenden. Rückrollen von API
und Frontend lässt die zusätzlichen Spalten und bereits erfassten Zeiten bestehen.
Die lokale Vorschau und ihre Beispieldaten gehören nicht zum Release.

Der zusätzliche vollständige Deploy-Test fand eine noch fehlende Compose-
Initialisierung für die parallel hinzugefügte Migration
`067_service_portal_screenshots.sql`. Der fehlende Mount wurde ebenfalls ergänzt,
damit eine neue Compose-Datenbank alle vorhandenen Migrationsdateien lädt.
Anschließend bestanden die vollständigen Tests für `cmd/upgrade-database` und
`deploy`.

## Produktive Veröffentlichung am 17.11.2026

Release `qdt-service-desk-technician-20261117` ist auf `rmm.q-dt.de` aktiviert und
`VERIFIED`. Migration 068 wurde in einer Transaktion mit kurzen Sperr- und
Ausführungsfristen angewendet. Nur `rmm-service-desk.service` wurde neu gestartet;
der Frontend-Webroot zeigt auf das neue Release. Der produktive Ticket-Einstieg
und seine Assets entsprechen dem geprüften separaten Webbuild.

Das Release-Binary wurde aus einer isolierten Quellkopie gebaut. Die Registrierung
der parallel vorbereiteten Portal-Screenshot-Routen ist darin entfernt; Migration
067 wurde nicht mit veröffentlicht. Haupt-RMM, Installer, Live-Gerätestatus,
Remote-Dienste und Dokumentation bleiben erhalten. Prüfsummen von 28 weiteren
Dateien, sieben Dienst-PIDs und 888 bestehenden Frontend-Dateien wurden vor und
nach der Aktivierung verglichen. Die bisherige Ticket-Einstiegsdatei blieb auch
bei der Verwendung von Hardlinks unverändert.

Live-Abnahme über die öffentliche, authentifizierte API: Ein eindeutig markiertes
internes Ticket unter `#Test-QDT / Clients` wurde erstellt. Notiz, 15 Minuten und
„Geschlossen“ wurden in einem Schritt gespeichert. Wiederholen derselben veralteten
Anforderung ergab 409; der Verlauf enthielt genau eine Buchung und die Summe 15.
Der History-Cursor lieferte den erwarteten Leerzustand. Testticket und kurzlebiger
Prüftoken wurden anschließend entfernt; das Audit bleibt erhalten. Es wurde kein
Kundenversand angelegt oder ausgelöst.

Anonyme Anfragen bleiben 401, fremde Agentenrouten am isolierten Dienst 404.
Dokumentations-Einstieg und alle geschützten Assets wurden öffentlich geprüft.
Der Browser lud den produktiven Einstieg und die Anmeldung; eine authentifizierte
produktive Browserinteraktion wurde nicht ausgeführt. Die visuelle Abnahme mit
echten Komponenten erfolgte zuvor lokal mit Beispieldaten.

- Binary-SHA-256: `559dd3e45aeabe5bc3763808b9c3ceda7d2d026697d86baff888fc8a676611aa`.
- Release und Manifest: `/var/tmp/qdt-service-desk-technician-20261117/`.
- Sicherung, Datenbankdump und Abnahme:
  `/var/backups/qdt-service-desk-technician-20261117/`.
- Manueller Rollback:
  `python3 /var/tmp/qdt-service-desk-technician-20261117/rollout.py rollback`.

Der automatische 15-Minuten-Rückrolltimer wurde erst nach erfolgreicher API- und
Dateiprüfung beendet. Ein manueller Rollback erhält die zusätzlichen Spalten und
bereits erfassten Benutzerzeiten; ein Datenbank-Restore ist dafür nicht nötig.
