# Vollständiger Ticketverlauf

Die Mitarbeiteransicht lädt zunächst die neuesten 200 Beiträge. Sind ältere
Beiträge vorhanden, ergänzt „Ältere Beiträge laden“ jeweils bis zu 200 weitere.
Interne Notizen und Kundenantworten behalten ihre chronologische Darstellung und
die bestehende Filterung. Entwürfe bleiben erhalten; die Leseposition wird beim
Nachladen um die zusätzlich eingefügte Höhe korrigiert. Fehler erlauben einen
erneuten Versuch, ohne bereits geladene Beiträge zu entfernen. Ein Ticketwechsel
oder erneutes Laden des aktuellen Verlaufs verwirft noch laufende ältere Anfragen.
Nach dem Senden einer Antwort zeigt die bestehende Aktualisierung wieder die
neuesten Beiträge; ältere Beiträge können anschließend erneut geladen werden.

## API

`GET /service_desk/tickets/<id>/` liefert zusätzlich `comments_has_more`.
`comments` bleibt ein Array in absteigender ID-Reihenfolge mit maximal 200
Einträgen. Zum Fortsetzen dieselbe URL mit
`?comments_before=<kleinste bisher geladene Kommentar-ID>` abrufen. Nur Beiträge
mit kleinerer ID werden zurückgegeben; neue Antworten verschieben die Seiten
nicht. Die vorhandenen Standort-, Kunden- und Gerätefilter gelten weiterhin.
Ungültige oder nicht positive Cursor ergeben HTTP 400; nicht zugängliche Tickets
bleiben HTTP 404. Auch Benutzer mit reinem Leserecht können ältere Beiträge laden.

Es wird weder eine Migration noch ein neuer Index benötigt: der bestehende Index
auf `(record_id,id)` unterstützt die Abfrage. API und Frontend können unabhängig
zurückgerollt werden. Ein älteres Frontend ignoriert das zusätzliche Feld; das
neue Frontend zeigt den Ladebutton erst mit der erweiterten API an.

## Prüfung und Bereitstellung

Die PostgreSQL-Integration prüft mehr als zwei Seiten, exakte Seitengrenzen,
leere Seiten, zwischenzeitlich neue Antworten, Kommentarinhalt und Sichtbarkeit,
ungültige Cursor sowie Standort- und Kontorechte. Die Frontendtests prüfen
Reihenfolge, Filter, Entwürfe, Leseposition, Wiederholung nach Fehlern,
Doppelklicks und verspätete Antworten nach Ticketwechsel oder Aktualisierung.

Lokal am 17.11.2026 bestanden: Service-Desk-/Graph-Tests gegen eine temporäre
PostgreSQL-18-Datenbank mit `-race`, 83 Frontendtests, vollständiger RMM-Webbuild
inklusive TypeScript-Prüfung und dedizierter Service-Desk-Webbuild. Beide Builds
melden lediglich Chunkgrößenwarnungen. Keine manuelle Browserabnahme durchgeführt.

Für die Bereitstellung das separate Service-Desk-Binary sowie den dedizierten
Service-Desk-Webbuild gemeinsam übernehmen. Auch der integrierte RMM-Webbuild
verwendet dieselbe Komponente. Den geteilten Checkout nicht als Ganzes ausrollen;
siehe `SERVICE_DESK_RMM_INTEGRATION.md`.

Die separate Kundenportalansicht und die eigenständigen Messenger-/Anhangslisten
wurden nicht erweitert. Diese Änderung ist lokal vorbereitet, nicht veröffentlicht.
