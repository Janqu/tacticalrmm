# Direkt bearbeitbare Dokumentseiten

Die Seitenansicht verwendet einen einzigen TipTap-/ProseMirror-Dokumentzustand. Interne `articlePage`-Knoten verteilen den Inhalt auf Papierformate; der Browser misst Schrift, Spalten, Bilder und die Fußnotenfläche. Strukturelle Split-/Join-Schritte erhalten Auswahlpositionen, Kommentaranker und die native Bearbeitungshistorie.

`portableDocument` entfernt Seitenhüllen und führt automatisch getrennte Absätze, Listen und Tabellen wieder zusammen. Automatische Umbrüche erzeugen keine gespeicherten Absatz- oder Seitenumbrüche. Explizite Seiten- und Abschnittswechsel bleiben gespeichert. Der Go-Vertrag und das Datenbankschema bleiben unverändert.

Fußnoten werden an ihren Markierungen dem Seitenende zugeordnet. Änderungen in den dortigen Rich-Text-Editoren schreiben in die bestehenden Fußnotenattribute; leere oder zu lange Entwürfe blockieren Navigation und Speichern bis zur Korrektur oder zum Verwerfen. Das Hauptmenüband formatiert die aktive Fußnote. Fortgesetzte Listen behalten ihre Nummerierung.

## Grenzen

Die Bearbeitung berechnet Umbrüche im Browser; Word und die LibreOffice-Druckvorschau können mit anderen Schriftmetriken abweichen. Fortlaufende Abschnitte mit anderem Papierformat oder anderer Spaltenzahl beginnen in der Bearbeitung auf einer neuen Seite; ein Hinweis erklärt dies. Die Druckvorschau berücksichtigt weiterhin den gespeicherten fortlaufenden Abschnitt. Tabellen mit seitenübergreifenden vertikal verbundenen Zellen und Elemente größer als eine Seite bleiben ungeteilt und zeigen einen Hinweis. Die Ansicht ist auf 200 Seiten begrenzt.

## Bereitstellung

`documentation_editable_pages_rollout.py` tauscht ausschließlich den Dokumentations-Einstieg samt neuen Hash-Assets aus. Vorher werden der nginx-Stand und die aktuellen API-/Dienst-/Konfigurationsprüfsummen erfasst. Die Veröffentlichung verwendet einen 15-Minuten-Rollbacktimer und eine Browserabnahme vor `verify`. Weder API-Neustart noch Migration sind erforderlich.
