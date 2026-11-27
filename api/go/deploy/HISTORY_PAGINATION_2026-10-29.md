# Gerätehistory mit serverseitiger Paginierung

Stand: 29. Oktober 2026. Lokal umgesetzt und geprüft, nicht ausgerollt.

## Verhalten

Das aktuelle Schwesterfrontend `tacticalrmm-web` verwendet ausschließlich
`GET /agents/v2/:agent_id/history/` für die Gerätehistory. Statt der vollständigen
Historie werden standardmäßig 100 Einträge angefordert; auswählbar sind 25, 50,
100 und 250. Seitenanzeige, Gesamtzahl sowie Zurück/Weiter beziehen sich auf die
serverseitig gefilterte Ergebnismenge. Die API begrenzt `page_size` weiterhin auf
1000; fehlende, nicht positive oder ungültige Größen verwenden den Standard 100.

Die kompakte Aktivitätsansicht fragt nur Seite 1 mit zehn Einträgen und
`ordering=-time` ab. Die Reihenfolge identischer Zeitstempel wird durch die ID
stabilisiert. Seiten können sich durch gleichzeitig neu entstehende Einträge
verschieben: Die bestehende API verwendet Seitenzahlen, keinen Snapshot/Cursor.

Die explizite Suche über „Suchen“ oder Enter erfasst Aktionstyp, Befehl,
Skriptname und Benutzer über alle Seiten hinweg. Sie berücksichtigt die
bestehenden Geräte-/Mandantenrechte bereits vor Count und LIMIT. Die Suche ist
case-insensitiv; Prozentzeichen, Unterstrich und Backslash werden als Text
behandelt. Höchstens 256 gültige Unicode-Zeichen sind zulässig. Ausgaben und
lokalisierte Aktionsbezeichnungen werden nicht durchsucht.

Die Sortierauswahl steuert die API für Zeit, Aktion, Skript/Befehl und Benutzer.
Die API sortiert Skriptläufe anhand ihres angezeigten Skriptnamens. Lokale
Spaltensortierung und lokale Suchfilterung sind für diese Tabelle abgeschaltet,
damit nicht lediglich die aktuelle Seite anders sortiert/gefiltert wird.

Suche, Sortierung und Seitengröße setzen auf Seite 1 zurück. Agentwechsel und
Wechsel der kompakten Ansicht setzen auch Suche und Sortierung zurück. Laufende
Leseanfragen werden abgebrochen; eine zusätzliche Anfragengeneration verhindert
verspätete Daten oder Fehler auch bei A→B→A. Unmount verhindert weitere Updates.
Wenn eine nicht mehr vorhandene Seite HTTP 404 liefert, wird einmalig Seite 1
angefordert. Andere Fehler bleiben sichtbar und lassen sich erneut prüfen.

„CSV: diese Seite“ exportiert ausschließlich die aktuell geladene, serverseitig
gefilterte/sortierte Seite. Der Knopf ist bei Laden, Fehler oder leerer Seite
deaktiviert. Datum wird formatiert, Skript-/Befehlsnamen bleiben ungekürzt; die
reine Output-Aktionsspalte wird ausgelassen. Es werden keine zusätzlichen Seiten
für einen impliziten Gesamtexport in den Browserspeicher geladen.

## Dateien und Prüfung

Backend: `internal/httpapi/agents_reads.go`,
`internal/httpapi/agent_history_pagination_test.go`.

Frontend: `src/api/agents.js`, `src/components/agents/HistoryTab.vue`,
`src/composables/useAgentHistory.js`, `tests/historyPagination.test.mjs` und
angepasste, erhaltene Tests in `tests/deviceOverview.test.mjs`.

- 18 Frontend-Tests: bestehende Overview-/Tabellenprüfungen sowie neue
  Verhaltenstests mit echten Vue-Reaktivitätsscopes; einschließlich CSV-Inhalt,
  API-URL/AbortSignal, Such-/Sortier-/Seitenwechsel, A→B→A, Unmount, Fehlern,
  leerer/ungültiger Antwort und einmaligem Rückfall auf Seite 1.
- PostgreSQL-Integrationstest mit sechs Teilfällen und über 1000 synthetischen
  History-Zeilen: Seiten/Links, identische Zeitstempel, Skriptnamen-Sortierung,
  Literal-Suche, gefilterte Gesamtzahl, Rollen-/Standortgrenzen, ungültige/leere
  Seiten, Standard/Maximum und unveränderte Legacy-Array-Antwort.
- Backend-Prüfungen mit Race-Detector: History-Paginierung, Authentifizierung,
  History-Callbacks und Skripthistory-Helfer bestanden.
- TypeScript-Prüfung und Produktionsbuild bestanden. Die vorhandene Warnung
  über große Bundles bleibt bestehen.
- Browserprüfung ausschließlich mit simulierten Antworten: Seite 2 und letzte
  Seite, deaktiviertes Weiter am Seitenende, seitenübergreifende Suche,
  Seitengröße 25 und älteste Einträge zuerst; keine JavaScript-Fehler beobachtet.
  Keine echten Geräteaktionen oder produktiven History-Abfragen.

Vorschaubild:
`/Users/jqueisser/.codex/visualizations/2026/10/29/01a1866e-e8c4-7833-bd07-e207f62316dd/history-pagination-preview.jpg`.

Reproduzierbare Prüfungen:

```sh
# Im Schwesterfrontend:
rtk proxy node --test tests/historyPagination.test.mjs tests/deviceOverview.test.mjs tests/tableSorting.test.mjs
rtk npm run build

# In api/go; ausschließlich gegen eine isolierte lokale Testdatenbank:
rtk proxy env TRMM_SCHEDULED_JOBS_TEST_POSTGRES=1 go test -race ./internal/httpapi -run 'Test(AgentHistoryPaginationPostgres|AgentRoutesRequireAuthentication|ScriptHistory|HistoryCallback|ScriptHistoryCallback)' -count=1
```

## Ausrollung und Kompatibilität

Keine Schemaänderung und kein Agentenupdate erforderlich. API mit Such- und
Skript-Sortierunterstützung vor oder gemeinsam mit dem Frontend ausrollen. Die
alte Go-API würde `search` ignorieren; ein isoliertes Frontend-Deployment würde
deshalb keine korrekte globale Suche garantieren.

Die alten `/agents/history/`- und `/agents/:agent_id/history/`-Routen behalten
ihren bisherigen Array-Vertrag für externe Integrationen. Sie bleiben
unbegrenzt. Unsere History-Oberfläche ruft sie nicht mehr auf. Eine spätere
Abschaltung/Begrenzung braucht eine gesonderte Erfassung ihrer Verbraucher.

Der lokale Gesamtbuild enthält weitere vorhandene Änderungen. Für eine
produktive Ausrollung deshalb den vorgesehenen Release-Stand gezielt prüfen;
dieses Dokument bestätigt keine Veröffentlichung des gesamten Arbeitsbaums.
