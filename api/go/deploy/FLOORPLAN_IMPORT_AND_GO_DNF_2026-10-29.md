# Raumpläne beim Kunden und Go-DNF-Controller

Stand: 29.10.2026. Implementiert und lokal/in isolierten Containern geprüft, noch nicht produktiv ausgerollt. Die zuvor erweiterten Linux-/macOS-Softwareansichten bleiben enthalten.

## Raumpläne

Im Kunden-/Standortbaum des Dashboards gibt es einen sichtbaren Link „Raumpläne öffnen“ sowie einen Kontextmenüeintrag. `/floorplans?client=...` begrenzt die Auswahl auf die zugänglichen Standorte dieses Kunden; `/floorplans?site=...` öffnet den Standort direkt. Ein einzelner Plan wird automatisch geöffnet. Explizite Kunden-/Standortverweise haben Vorrang vor der zuletzt gespeicherten Auswahl. Unzugängliche oder widersprüchliche Verweise führen nicht zu einem anderen Kunden. Ungespeicherte Änderungen behalten den vorhandenen Verwerfschutz.

Im Eigenschaftenbereich eines gespeicherten Plans lassen sich PDF, SVG, PNG, JPEG, WebP, GIF und BMP importieren. Bei mehrseitigen PDFs wird eine Seite ausgewählt. Dateigrenzen: Quelle 25 MiB, gerenderte PNG-Vorschau 10 MiB, maximal 16 Megapixel im Go-Backend. Der Browser erzeugt eine verkleinerte Vorschau mit höchstens 4096 Pixeln je Seite. PDF.js 6.4.299 rendert PDF-Seiten; DOMPurify 3.4.17 bereinigt SVGs, externe Referenzen und aktive Inhalte werden entfernt. Keine Inline-Einbindung des hochgeladenen SVG-Dokuments.

Der Hintergrund wird im SVG-Editor unter Räumen, Geräten, Anschlüssen und Racks gezeichnet. Er nimmt keine Zeigerereignisse an und bleibt beim Verschieben der Objekte fest. Deckkraft ist einstellbar. Bei einem noch leeren Plan werden die Abmessungen an die Vorlage angepasst; bestehende Platzierungen werden nicht skaliert oder verschoben. „Vorlage vom Plan lösen“ verändert erst den Entwurf, anschließend explizit speichern. Während eines Imports ist Speichern gesperrt.

Das Originaldokument wird nicht auf den Server übertragen. Gespeichert wird die gerenderte PNG-Vorschau mit dem vorhandenen verschlüsselten Dokumentenspeicher und dessen Schlüsselkonfiguration (`InventoryAttachmentKeyFile`). Zugriff erfordert die bestehenden Inventar-/Standortrechte. Fremde Plan-/Hintergrundzuordnungen und alte Editoren ohne Vorlagenfeld werden abgewiesen. Maximal 20 unveränderliche Vorlagenversionen je Plan; gelöste Versionen bleiben für vorhandene Referenzen/Entwürfe erhalten und zählen mit. Löschen des Plans/Standorts entfernt seine Vorlagen per Datenbank-Cascade.

Neue Go-Endpunkte:

- `POST /qdt_inventory/plans/:id/backgrounds/`: genau eine PNG-Vorschau als Multipart-Datei. Fügt eine unveränderliche Vorlagenversion hinzu, ändert den Plan noch nicht.
- `GET /qdt_inventory/plans/:id/backgrounds/:background/`: authentifiziertes PNG, `no-store`, `nosniff`, restriktive CSP.
- Die vorhandene Plan-PUT-API speichert `background_id` und `background_opacity` mit `expected_version`.

Migration `061_floorplan_backgrounds.sql` ist wiederholbar und im Go-Upgrader sowie Compose eingebunden. Beim Ausrollen zuerst die Migration anwenden, dann Go-API und die gezielt abgegrenzte Frontend-Version veröffentlichen. Der neue Upload benötigt keinen Python-Dienst und keine serverseitigen PDF-/SVG-Konverter.

## DNF4 ohne QDT-Python-Helfer

Der QDT-Helfer `agent/patch_dnf.py` und sein Interpreter-/Plugin-Aufruf wurden entfernt. `agent/patch_dnf_unix.go` steuert die vorhandenen nativen DNF4-/RPM-Kommandos aus Go. Der von der Distribution installierte DNF4-Paketmanager hat seine eigenen Laufzeitabhängigkeiten; diese werden nicht ersetzt oder entfernt.

Die Vorschau lädt die native aufgelöste Paketmenge in ein privates temporäres Verzeichnis, prüft Signaturen mit bereits vertrauenswürdigen Schlüsseln und liest Paketidentitäten mit RPM. Kein Schlüsselimport, keine Paketinstallation in dieser Phase. Neuinstallationen von Abhängigkeiten und echte Upgrades werden vollständig angezeigt; Entfernen/Obsoletes, Downgrades, Reinstallationen und Install-only-Pakete (zum Beispiel Kernel) sowie mehrere installierte Versionen desselben Pakets werden abgewiesen. Ein geänderter RPM-Bestand macht die Vorschau ungültig.

Nach Freigabe vergleicht Go die erneut aufgelöste Paketmenge mit der gespeicherten Transaktion. Die Installation erfolgt über ein exaktes DNF4-`history replay`-Dokument, einschließlich der ausgehenden und eingehenden NEVRAs und Abhängigkeitskennzeichnung. DNF prüft abweichende Ausgangsversionen und zusätzliche Pakete selbst. Es werden niemals `--ignore-installed`, `--ignore-extras`, `--skip-unavailable`, `--nogpgcheck` oder `--allowerasing` gesetzt. Repository-GPG-Prüfung bleibt an, automatische Schlüsselimporte sind abgeschaltet. Nach dem Download erfolgt die Installation aus dem Cache; der installierende Prozess wird bei einem Browser-Timeout nicht beendet. Journal, Freigabehash, Einzelausführung und abschließende Versionsprüfung bleiben erhalten.

DNF4 mit `history replay` und Transaktionsformat `0.0` ist erforderlich. Ältere YUM-Versionen, DNF5 oder nicht unterstützte Replay-Formate brechen mit einem Fehler ab. Die Vorschau benötigt gegenüber dem bisherigen reinen Metadatenweg zusätzlichen Downloadplatz und Zeit.

Primärdokumentation: [DNF-Kommandos](https://dnf.readthedocs.io/en/stable/command_ref.html), [Transaktionsformat](https://dnf.readthedocs.io/en/latest/transaction_json.html), [PDF.js-Beispiele](https://mozilla.github.io/pdf.js/examples/).

## Nachweise

- 48 gezielte Frontendtests für Grundrissmodell, Kundenscope und die vorherigen Software-/Update-Erweiterungen erfolgreich.
- Go-Plan-Integration gegen eine eigene PostgreSQL-16-Instanz: Migration wiederholbar, Rechte, verschlüsselter PNG-Roundtrip, gespeicherte Deckkraft, fremde Referenz und Versionsschutz.
- Browserprüfung mit Beispieldaten: zweite Seite einer PDF, PNG und SVG importiert, Gerät darüber platziert und gespeichert. Die Browser-API war dabei simuliert; die Go-Dateiablage ist separat mit PostgreSQL getestet.
- Echter DNF4-Test im eigenen Debian-Container: signierte RPMs einschließlich neuer Abhängigkeit installiert und verifiziert; veränderte Freigabe, fehlender Signaturschlüssel und eine native Install-only-Regel abgewiesen.
- Go-Unit-Tests für Replay-Manifeste, NEVRA-Normalisierung und Abhängigkeitskennzeichnung sowie bestehende Transaktions-/macOS-Tests.

Keine produktiven Geräte, Kundendaten oder Betriebssystemupdates wurden für diese Tests verändert. Für die Veröffentlichung ist eine neue Agent-Version erforderlich; die bestehende unveränderliche qdt17-Veröffentlichung bleibt unverändert.
