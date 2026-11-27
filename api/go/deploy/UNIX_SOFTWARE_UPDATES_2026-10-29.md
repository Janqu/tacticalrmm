# Software und Updates für Linux und macOS

Stand: 29.10.2026. Implementiert und lokal geprüft; diese Erweiterung wurde noch nicht produktiv ausgerollt.

## Verhalten

- Der Tab Software zeigt unter Linux den installierten Paketbestand mit Version, Architektur und Quelle. Er verwendet dieselben vorhandenen APT-/RPM-/APK-/pkg-Parser wie die Patchinventur.
- Unter macOS liest der Agent `Contents/Info.plist` aus App-Bundles in `/Applications`, `/System/Applications`, `/System/Library/CoreServices` und `/Users/*/Applications`. Symlinks werden nicht verfolgt; verschachtelte Helfer innerhalb eines App-Bundles werden nicht einzeln aufgeführt. Identität ist der vollständige App-Pfad, damit gleichnamige Apps getrennt bleiben. Homebrew-/MacPorts-Pakete und App-Store-Updates sind nicht separat enthalten.
- Der Tab Updates zeigt unter Linux die vorhandene native Inventur und für APT/DNF4-kompatible Systeme die vorhandene Transaktionsvorschau und Freigabe.
- Unter macOS liest der Agent verfügbare Apple-Updates mit `softwareupdate --list`. Unbekannte oder unvollständige Ausgabe ergibt einen unvollständigen Scan, keinen erfolgreichen Leerbestand. Ein von Apple angekündigter Neustart wird als „Neustart bei Installation“ angezeigt.
- macOS-Updates werden angezeigt; eine RMM-Installation wird nicht angeboten. Installation über die Softwareaktualisierung auf dem Mac oder eine vorhandene MDM-Verwaltung. Apple beschreibt die Anforderungen für unbeaufsichtigte Updates und Bootstrap-Token hier: https://support.apple.com/guide/deployment/install-and-enforce-software-updates-depd30715cbb/web
- Installation und Deinstallation neuer Software für Unix sind nicht Teil dieser Bestandsansicht. Die vorhandenen Windows-Funktionen bleiben erhalten.

## API und Agent

`GET /agents/:agent_id/software-inventory/` ist authentifiziert, auf den Geräte-/Standortbereich beschränkt und benötigt `can_list_software` (entsprechend dem bestehenden Software-GET). Patch-Verwaltungsrechte werden dafür nicht benötigt. HEAD behält die bestehende `requireRead`-Berechtigungssemantik.

Der neue RPC `softwareinventory` liefert dieselbe validierte Inventurstruktur wie `patchinventory`. Für macOS trennt er App-Bestand und Apple-Updateprüfung, sodass Software-Lesen keinen Apple-Updatescan startet. Auf Windows verwendet die Oberfläche weiterhin die vorhandene Software-API.

Die API liefert das Feld `transactions_supported` aus einer serverseitigen Plattform-/Paketmanager-Freigabeliste. Die Agent-seitige Prüfung vor jeder Installation bleibt maßgeblich. Angegebene Fähigkeiten eines Agenten können diese Freigabeliste nicht erweitern.

Abfragen erfolgen auf Anforderung. Bei Geräte-/Moduswechsel und Schließen werden HTTP-Abfragen abgebrochen und verspätete Antworten verworfen. Fehler beim erneuten Prüfen erhalten den zuletzt erfolgreich gelesenen Bestand samt Zeitstempel.

## Ausrollen

Neue API, Oberfläche und Agent zusammen veröffentlichen. Der veröffentlichte qdt17-Agent kennt `softwareinventory` noch nicht. Keine bestehende unveränderliche Agent-Version überschreiben; eine neue signierte Version verwenden.

Bei der isolierten Patch-API auch die Anwendungs-Allowlist für `/agents/:id/software-inventory/` erweitern. Die nginx-Routen des Patch-Deploy-Helfers und das globale HTTP-Zeitlimit berücksichtigen den neuen Endpunkt bereits. Der isolierte Standalone-Patchbuild allein aktualisiert den Software-Tab des Hauptdashboards nicht; dieser benötigt ebenfalls einen gezielt abgegrenzten Frontend-Release.

## Verifikation

- API: Authentifizierung, Software-/Patch-Rechtetrennung, Fähigkeiten, Timeout und bisherige Inventurvalidierung.
- Frontend: Software-Modus, macOS ohne Installationsauswahl, Wechsel des Geräts/Modus, Abbruch und verspätete Antworten, bestehende Transaktions- und Freigabeprüfungen.
- Agent: macOS-App- und Updateparser einschließlich unbekannter Ausgabe, Duplikaten und unvollständiger Metadaten. Optionaler lokaler Lesetest: `QDT_TEST_MAC_INVENTORY=1 go test ./agent -run TestMac -v`.
- Produktionsbuild und TypeScript-Prüfung der Oberfläche; Agent-Kompilierung für Linux und Windows.

Verifiziert: 21 Frontendtests erfolgreich; API-Inventur-/Transaktionstests erfolgreich; TypeScript und Vite-Produktionsbuild erfolgreich. Der echte lokale macOS-Lesetest hat 467 Apps und drei verfügbare Apple-Updates erkannt.

Keine Betriebssystem- oder Softwareinstallationen werden durch diese Prüfungen ausgelöst.
