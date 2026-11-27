# Persönliche Ticketansichten im Benutzerkonto

Gespeicherte Ansichten liegen in `go_service_saved_views`, ausschließlich unter der ID des angemeldeten Kontos. GET/PUT `/service_desk/saved-views/` erlauben bis zu 20 benannte Kombinationen derselben neun Filter. Benutzer-IDs werden nicht vom Client angenommen. Normale Service-Desk-Leseberechtigung reicht zur Verwaltung der eigenen Ansichten; Agenten und Installer sind ausgeschlossen. Das Anwenden einer Ansicht prüft weiterhin die zugänglichen Standorte; Ticketabfragen behalten ihre serverseitige Berechtigungsprüfung.

Die Sammlung besitzt eine serverseitige Version. Konkurrierende Schreibversuche auf demselben Stand ergeben HTTP 409; das Formular bleibt erhalten und fordert zum Neuladen auf. Auch eine leere, zuvor gespeicherte Sammlung behält ihre Version. Damit können gelöschte Ansichten nicht durch einen veralteten Browser unbemerkt zurückkehren. JSON-Felder, Namen, IDs, Filterwerte und Größen werden auf dem Server validiert. Antworten sind `Cache-Control: no-store`. Die Eigentümerverknüpfung wird beim Löschen des Benutzerkontos mit entfernt.

## Bestehende Browseransichten

Beim ersten Öffnen mit noch unbenutzter Kontosammlung werden bestehende lokale Ansichten automatisch übertragen. Existieren im Konto schon Ansichten, bietet die Oberfläche „Browseransichten ins Konto übernehmen“ an. Namenskonflikte werden durch einen lokalen Namenszusatz aufgelöst, identische Einträge ausgelassen. Es gibt keine Teilübernahme beim Überschreiten des Limits. Erst nach bestätigter Kontospeicherung wird die alte lokale Sammlung entfernt. Bei Netzwerkfehlern oder Versionskonflikten bleibt sie bestehen. Gesperrter lokaler Speicher verhindert die Kontospeicherung nicht. Die zuletzt aktive Filterkombination bleibt weiterhin eine separate Browserpräferenz.

## Validierung

- 97 Frontendtests: unter anderem zwei unabhängige Browser-Speicher, Kontotrennung, Konflikte, fehlgeschlagener Import, Zusammenführung, Löschen/Wiederherstellen und Offlinefehler.
- PostgreSQL-Integration für Eigentümertrennung, parallele Schreibversuche, ungültige Werte und Eigentümerfelder, Versionskonflikte, Leerzustand und Kontolöschung. Migration zweimal angewendet.
- Bestehende Service-Desk-PostgreSQL-Tests einschließlich Kanälen und Dokumentation bestanden.
- Vollständiger Frontend-Build mit Typprüfung, separater Service-Desk-Build und isoliertes Linux-Service-Desk-Binary erfolgreich gebaut.
- Lokale Browser-Abnahme: zwei vorhandene Ansichten automatisch übertragen, Filterwechsel bestätigt, Konsole fehlerfrei.

## Rollout

Bei lokalen Compose-Neuinstallationen wird Migration 066 beim Initialisieren der Datenbank ausgeführt. Für ein bestehendes lokales Compose-Datenvolume aus `api/go` zuerst `go run ./cmd/upgrade-database --root ../..` als Vorschau ausführen. Erst mit `--apply` wird das angezeigte Migrationspaket ausgeführt.

`service_desk_account_views_rollout.py` sichert den bestehenden Service Desk, wendet ausschließlich die additive Migration 066 an und ersetzt nur das separate Service-Desk-Binary sowie den Ticket-Einstieg und neue Assets. Haupt-API, Installer, bestehende Einstellungen und Dokumentationsdateien werden durch Hash-/Prozessprüfungen geschützt. Eine Rückrollsicherung stellt Frontend und Service-Desk-Binary wieder her und erhält neue Kontodaten. Ein Datenbank-Restore ist dafür nicht erforderlich.

## Live-Abnahme und Abschluss

Release `qdt-service-desk-20261030-account-views` ist live aktiviert und `VERIFIED`. Eine temporäre Browseransicht wurde automatisch migriert, als Eintrag des angemeldeten Kontos in PostgreSQL bestätigt und in einem zweiten Tab geladen. Eine veraltete Änderung im zweiten Tab ergab den vorgesehenen Konflikt samt Erhalt des eingegebenen Namens. Aktualisieren, Neuladen, Löschen und Wiederherstellen wurden geprüft. Die temporäre Ansicht wurde anschließend entfernt; Neuladen beider Tabs ließ sie nicht wieder erscheinen. Der bestehende Twilio-Eingangskanal blieb aktiv. Dokumentation und erste Browserkonsole wurden geprüft.

Die Abschlussprüfung bestätigte unveränderte Hauptprogramme, Hauptprozesse, Einstellungen und bestehende Frontenddateien. Anonyme GET/PUT-Anfragen werden mit 401 abgewiesen; das Kundenportal stellt den Endpunkt nicht bereit (404). Der Rückrolltimer wurde beendet. Die lokale Wegwerf-Testdatenbank wurde entfernt.
