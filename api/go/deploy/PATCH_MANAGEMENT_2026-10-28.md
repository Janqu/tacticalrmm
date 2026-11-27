# Patch Management: Windows und Linux

Dieses Dokument beschreibt die erste Bestandsstufe. Der anschließende Ausbau mit Vorschau, Freigabe und Installation ist in [PATCH_TRANSACTIONS_2026-10-28.md](PATCH_TRANSACTIONS_2026-10-28.md) dokumentiert.

Stand 28. Oktober 2026. Auf Wunsch des Benutzers um eine gemeinsame Patchübersicht erweitert. Umsetzung in Go-API, `rmmagent` und `tacticalrmm-web`; noch nicht deployt. Keine Updates auf echten Geräten installiert.

## Umfang dieser Ausbaustufe

Die vorhandene Windows-Freigabe-/Installationsverwaltung bleibt im Updates-Tab verfügbar. Darüber steht jetzt eine gemeinsame Bestandsprüfung für Windows und Linux. Die Prüfung wird manuell ausgelöst; es gibt keine zusätzlichen Hintergrundscans beim Gerätewechsel.

Die Übersicht zeigt gemeldete Pakete bzw. Windows-Updates, offene Updates, von der Quelle als Sicherheit markierte Updates, verfügbaren Neustartstatus, Scanzeit und Paketmanager. Filter nach offenen Updates, Sicherheitsupdates und allen Paketen arbeiten lokal. Versionen, Architektur, Quellen und unter Windows KBs sind sichtbar. Ein fehlender Neustartstatus bleibt unbekannt. Fehler beim Nachladen erhalten den datierten vorherigen Stand; Gerätewechsel und Unmount brechen die HTTP-Anfrage ab und verhindern das Übernehmen später Antworten.

Die Referenzfunktionen orientieren sich an Paketübersicht, Sicherheitsmarkierungen, Quellen und Neustartstatus von [Patchmon](https://patchmon.net/features/patch-management). Transaktionsvorschau, Freigabe, Wartungsfenster, Ausführung und Audit-Historie sind weitere dort beschriebene Funktionen; neue Linux-Installationsabläufe wurden in diesem Schritt nicht implementiert. Der Vergleich ist eine Funktionsreferenz, keine übernommene Implementierung.

## Agent

- Windows: stabile WUA-Update-ID, KB-Liste, Schweregrad und nativer Neustartstatus. Die Security-Updates-Kategorie wird zusätzlich über ihre sprachunabhängige GUID erkannt. [Microsoft-Klassifikationen](https://github.com/microsoft/WindowsServerUpdateServicesConfig/blob/master/WindowsServerUpdateServicesConfig.ps1)
- APT: installierter Bestand mit Architektur und Installationszustand. Entfernte Pakete mit verbliebenen Konfigurationsdateien zählen nicht als installiert. Multiarch-Pakete werden beim Updateabgleich getrennt behandelt. Fehlgeschlagene Updateabfragen erhalten die installierte Liste und liefern einen Fehler, statt keine offenen Updates vorzutäuschen. Die Paketquellen erfassen klassische `.list`-Dateien einschließlich Optionen sowie Deb822-`.sources`-Dateien. [dpkg-query-Format](https://manpages.debian.org/trixie/dpkg/dpkg-query.1.en.html)
- DNF/YUM: RPM-Bestand einschließlich Epoch/Version/Release und Architektur; Update- und Sicherheitsabgleich über Cache-only-Abfragen. Exitcode 100 bedeutet vorhandene Updates und wird ausschließlich bei `check-update` als Erfolg behandelt. Paketquellen kommen aus `repolist`. [DNF-Referenz](https://dnf.readthedocs.io/en/stable/command_ref.html)
- Vorhandene APK- und FreeBSD-pkg-Inventur bleiben nutzbar. Erkannte, aber noch nicht implementierte zypper-/pacman-Parser melden sich als nicht unterstützt.
- Linux-Abfragen verwenden den vorhandenen Paketcache. Die Oberfläche weist ausdrücklich darauf hin, dass dessen Alter nicht geprüft wird. Es wird kein Paketindex aktualisiert und keine Paketinstallation gestartet.
- Ein vorhandener `/var/run/reboot-required`-Marker meldet Neustartbedarf. Ein fehlender Marker oder ein nicht ermittelbarer Status führt zu „Nicht ermittelt“; daraus wird kein bestätigtes „Nein“ abgeleitet.
- Die Patchinventur wird vor MessagePack über JSON normalisiert. Dadurch bleiben auch verschachtelte Zeitstempel JSON-kompatibel; die API weist MessagePack-Extensions bewusst zurück.
- Linux-Kommandos sind auf jeweils 25 Sekunden plus höchstens 2 Sekunden Pipe-Nachlauf begrenzt. Namen und Argumente werden direkt an `exec.CommandContext` übergeben.
- Das vorhandene MessagePack-Antwortlimit der API beträgt 1 MiB. Oberhalb von 700 KiB JSON-Nutzlast wird die Paketliste gekürzt, offene Updates werden bevorzugt. Ein solcher Bericht ist ausdrücklich unvollständig und trägt einen Hinweis. Die angezeigten Zähler beziehen sich auf die gemeldeten Einträge. Noch größere Metadaten ohne kürzbare Paketliste werden abgewiesen. Eine vollständige paginierte Inventur großer Systeme ist ein weiterer Ausbauschritt.

## API und Oberfläche

`GET /agents/:agent_id/patch-inventory/` verwendet die bestehende Anmeldung, `can_manage_winupdates` und den Geräte-/Kundenbereich des Benutzers. Erst danach wird `patchinventory` über den vorhandenen Agentenbus abgefragt. Agenten-ID, Zeitstempel, Pflichtfelder und eindeutige IDs werden vor der Antwort geprüft. Für ältere Agenten ohne eigene Paket-IDs werden Ansichts-IDs erzeugt; fehlende Angaben zur Scanqualität bleiben unbekannt. Repository-URLs werden vor der Browserausgabe von Userinfo, Query und Fragment befreit.

Die API wartet höchstens 120 Sekunden auf die Agentenantwort; der HTTP-Kontext erlaubt 130 und der neue Axios-Leser 140 Sekunden. Nicht erreichbare Agenten, Timeouts und ungültige Antworten haben unterschiedliche Fehlerstatus. Es werden keine Agentenfähigkeiten allein anhand einer Versionsnummer angenommen. Vor Ausrollung die API-Proxy-Timeouts gegen diesen neuen Lesepfad prüfen.

Die bisherige Windows-Liste ignoriert späte Antworten nach einem Gerätewechsel. Der API-Leser verschluckt Fehler nicht mehr; die Oberfläche gibt ihren Ladezustand auch nach einem Fehler frei. Linux-Geräte lösen keine Windows-Listenabfrage mehr aus.

## Prüfung

- Gezielte Agententests: APT-Architekturen/Installationszustand, APT-Abfragefehler, Repositoryformate, DNF/YUM-Exitcodes, architekturspezifische Kandidaten, Neustartmarker, sprachunabhängige Windows-Kategorie, MessagePack-Zeitstempel und große Inventare.
- Windows-amd64- und Linux-amd64-Testprogramme erfolgreich mit `CGO_ENABLED=0` cross-kompiliert. Die gezielten Agententests laufen auf dem lokalen macOS mit isolierten Testkommandos.
- API-Tests für Pflichtfelder, Gerätebindung, doppelte IDs, ältere Agenten, Scanqualität, URL-Bereinigung, Transportfehler, Request-Timeouts und fehlende Anmeldung bestanden. Vorhandene Windows-Update- und Routenprüfungen bestanden.
- Sieben neue funktionale Frontendtests: manuelle Scans, lokale Filter, konkurrierende Scans, Fehlererholung, Abbruch/Agentenwechsel und Schutz der bisherigen Windows-Liste. Zusammen mit den relevanten Remote-Background-/Transfer-/UI-Tests bestehen 134 Tests.
- TypeScript-Prüfung, Frontend-Produktionsbuild und Diff-Prüfungen bestanden. Der vorhandene Hinweis auf große Frontend-Bundles bleibt bestehen.
- Browserprüfung ausschließlich mit simulierten Daten: Linux-Bestand, Sicherheitsfilter, erneuter Scan mit Fehler und erhaltener Liste, Gerätewechsel zu Windows, KB und Neustartanzeige. Vorschau: `/Users/jqueisser/.codex/visualizations/2026/10/28/01a18394-e0f7-7f21-af92-1d079133511e/patch-management-linux-preview.png`.

## Weitere Ausbauschritte

Für eine Linux-Installationsverwaltung sind als nächster geschlossener Funktionsumfang eine native Transaktionsvorschau, Paket-/Versionsbindung der Freigabe, genau einmalige Ausführung, Fortschritt und nachvollziehbare Ergebnisse erforderlich. Danach lassen sich Wartungsfenster, gestaffelte Rollouts und zentrale Berichte ergänzen. Ein Update aller Pakete wird aus einem bloßen Inventarbericht nicht automatisch ausgelöst.

Vor einer Veröffentlichung müssen API, Oberfläche und neue Agenten gemeinsam geprüft werden. Diese Änderungen enthalten weder einen neuen signierten Windows-Agenten noch einen Rollout an bestehende Geräte. Echte Windows-/Linux-Paketmanager-Laufzeittests und Pakettransaktionen stehen aus.
