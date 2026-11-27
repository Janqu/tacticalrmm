# Dokumentseiten und formatierte Fußnoten

Der Editor speichert Fußnoten als begrenztes TipTap-Dokument in `noteContent`; `noteText` bleibt als abgeleiteter Klartext für bestehende Dokumente erhalten. DOCX verwendet native Word-Fußnoten mit Textformatierung, Listen und Links.

POST `/service_desk/articles/preview/` nimmt einen ungespeicherten Artikelentwurf entgegen, prüft Standort- und Leserechte und das geschlossene Dokumentschema und liefert PDF ohne Artikeländerung. Keine externen DOCX-Dateien werden an den Renderer weitergereicht.

## Renderer bauen

Im Frontend `node scripts/build-document-renderer.mjs /tmp/qdt-document-preview-image/word.cjs` ausführen. `worker.cjs` und `Dockerfile` in denselben Buildkontext kopieren und `docker build -t qdt-document-preview:20261029-pages` ausführen. `qdt-document-preview.service` über den Installer bereitstellen. Der Installer erwartet die Unit unter `/var/tmp/qdt-document-preview.service`.

Der Container hat kein Netzwerk, ein schreibgeschütztes Dateisystem und läuft als UID 65534 mit begrenztem RAM, CPU, Prozessen und temporärem Speicher. Die API erreicht ihn ausschließlich über `/run/qdt-document-preview/render.sock`. Die PDF-Konvertierung hat ein Zeitlimit und temporäre Profile werden entfernt.

Die Seitenansicht verwendet denselben DOCX-Exporter wie der Download und berechnet Seitenumbrüche, Abschnittsformate, Spalten, Kopf-/Fußzeilen und Fußnoten mit LibreOffice. Die installierten Ersatzschriften können zu Abweichungen gegenüber Microsoft Word führen. Die Schreibansicht bleibt ein bearbeitbarer Textfluss; die separate berechnete Seitenansicht bietet Zoom und PDF-Download.
