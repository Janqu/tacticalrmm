# Windows-Setup: Fehlerdiagnose — 28. Oktober 2026

## Befund

Auf Schlocker0120 schlägt Easy Setup nach einigen Minuten mit der allgemeinen Fehlermeldung fehl. Download und Signaturprüfung wurden vorher bestätigt. Auf dem Server besteht weiterhin nur der alte Agent-Datensatz (letzte Meldung 30. Januar 2026). Die aktuelle Schlocker-Freigabe ist gültig und nicht verbraucht. Daraus folgt keine Aussage über den lokalen Dienst oder die Registry auf dem Rechner: Der Agent ist nicht erreichbar und eine lokale Diagnose liegt noch nicht vor.

Vor dem ersten Eingriff war die produktive Bootstrap-Datei `/opt/rmm-go-trial/setup-v1.exe`, SHA-256 `db975ae591ef767578aa493e00921573734e272637d5214f8a23e0d156bc3048`. Dieser Bootstrap verwarf die Ausgabe des eigentlichen Agent-Installers. Erfolgreiche `go-resty`-Anfragen werden zusätzlich vom regulären nginx-Zugriffslog ausgenommen; fehlende Zugriffszeilen beweisen daher keinen fehlenden API-Aufruf. Die konkrete Ursache des Installationsabbruchs ist noch nicht bestätigt.

## Lokale Änderung

Der Bootstrap startet den Agent-Installer mit explizitem `-logto stdout`. stdout und stderr gehen gemeinsam in einen begrenzten Speicherpuffer. Nur fest vorgegebene deutsche Meldungen und Phasennamen werden ausgegeben: Registrierung, Diensteinrichtung, Dienststart sowie bekannte Fehler wie alte Installation, abgelaufene Freigabe, veralteter Download, DNS-, TLS-, Netzwerk- und Dateizugriffsfehler. Unbekannte Fehler zeigen den numerischen Exit-Code. Startfehler und Ablauf des gesamten Setup-Zeitlimits werden gesondert beschrieben. Rohausgabe und Zugangsdaten werden weder angezeigt noch in Dateien geschrieben. Eine Registrierung wird weiterhin nicht automatisch wiederholt.

Der Build enthält auch die bereits vorhandenen lokalen Verbesserungen gegenüber dem produktiven v1: Prüfung beider Registry-Ansichten, maschinenweite Installationssperre, Wiederholung vorübergehender Downloadfehler und Kontrolle des gestarteten Dienstes. Bestehende Installationen werden nicht automatisch entfernt.

## Prüfung und Veröffentlichung

- `go test -race ./cmd/windows-setup ./cmd/build-agents` mit Go 1.27.3 erfolgreich. Die Tests prüfen geteilte Ausgabeblöcke, begrenzten Speicher, Fehlerklassen, echte Kindprozesse, Startfehler, Zeitlimits und das Verbergen von Geheimnissen.
- Windows-amd64-Build erfolgreich.
- Kandidat: `/private/tmp/qdt-setup-diagnostics-unsigned.exe`
- SHA-256: `70369fb50fb05ca544d3acbd408306cccd38505245985ad4bccb68def351b09e`
- Vorbereitetes lokales Signierskript: `/private/tmp/qdt-setup-diagnostics-sign.command` (Syntaxprüfung erfolgreich, PIN-Eingabe ausschließlich lokal über `-askpass`).

Der Hardwaretoken war zunächst nicht angeschlossen. Nach Anschluss wurde der geprüfte Kandidat mit dem QDT-Token signiert. Authenticode-Signatur, RFC3161-Zeitstempel, Zertifikatskette und CRL-Prüfung bestehen laut `osslsigncode verify`.

- Signierte Datei lokal: `/private/tmp/qdt-setup-diagnostics-signed.exe` (7.360.224 Bytes)
- Signierter SHA-256: `5c1b3e151b2959f379f0857ef7a22181206db4614becc12f5d0c55804e3963c0`
- Produktive Datei: `/opt/rmm-go-trial/setup-5c1b3e151b2959f3.exe`
- Konfiguration: `WINDOWS_SETUP_FILE` und `WINDOWS_SETUP_SHA256` in `/etc/rmm-go-trial-agent-release.env`
- Sicherung und Rückrollskript: `/var/backups/qdt-setup-diagnostics-20261028-1793215310512/rollback.sh`

Die Datei wurde über direktes SSH/SCP mit dem bereits autorisierten Ed25519-Schlüssel im System-SSH-Agenten hochgeladen. Die konfigurierte ProxyJump-/Keeper-Verbindung war nicht verfügbar. Die Aktivierung erfolgte über den bestehenden RMM-Agenten des Servers. Nur `rmm-go-installer` wurde neu gestartet; andere API-Dienste übernehmen die gemeinsamen Setup-Werte erst bei ihrem nächsten regulären Neustart. Alle öffentlichen Installer-Routen zeigen bereits auf `rmm-go-installer`.

Upload-Hash, Lesbarkeit für den Dienstbenutzer und die tatsächlich geladenen Datei-/Hash-Werte im laufenden Installer-Prozess wurden geprüft. Lokale und öffentliche Installer-Routen liefern ohne Anmeldung HTTP 401. `nginx`, `rmm-go-installer` und `rmm-go-trial` sind aktiv. Die Sicherung enthält eine `VERIFIED`-Markierung. Es wurde weder ein Gerät registriert noch eine Windows-Installation ausgelöst; ein authentifizierter Download wurde nicht zusätzlich ausgeführt.

Ein neuer Bootstrap erfordert ein erneutes Herunterladen der personalisierten EXE; vorhandene Kopien aktualisieren sich nicht selbst. Eine erfolgreiche reale Windows-Installation und die konkrete Fehlerursache auf Schlocker0120 bleiben zu prüfen.

## Weitere Optimierung: Zuverlässigkeit und Fortschritt

Die feste Auswahl von Installationsphasen wird jetzt unmittelbar in der Konsole ausgegeben. Zusätzliche Ausgabe desselben Schritts erzeugt keine doppelten Meldungen. Die zuletzt vorkommende Phasen- oder Fehlermeldung zählt, unabhängig von der Reihenfolge der Suchbegriffe im Programm. Rohausgabe bleibt verborgen. Download, digitale Signaturprüfung und Freigabe-Erneuerung sind getrennt sichtbar; vorübergehende Downloadfehler zeigen den nächsten Versuch von höchstens drei Versuchen.

Nach erfolgreicher Download- und Signaturprüfung wird die Installationsfreigabe nochmals aufgelöst. Dadurch erhält der eigentliche Installer einen frischen kurzlebigen Token; Download und Zertifikatsprüfung verbrauchen nicht bereits dessen zehnminütige Gültigkeit. Die ursprüngliche Freigabe muss weiterhin gültig, berechtigt und unverbraucht sein. Der Hash der frisch aufgelösten Veröffentlichung muss zum bereits geprüften Agent passen. Bei einem zwischenzeitlichen Versionswechsel wird kein Installer gestartet; die Meldung fordert zum erneuten Start derselben Setup-EXE auf. Die Registrierung wird nicht wiederholt und die ursprüngliche Gültigkeitsdauer der Freigabe nicht verlängert.

Damit entstehen pro normalem Setup zwei Auflösungsanfragen. Das unveränderte Serverlimit von 30 Anfragen pro Minute und Quell-IP gilt gemeinsam für beide. Bei vielen gleichzeitigen Installationen hinter derselben NAT-Adresse können deshalb früher HTTP-429-Antworten auftreten.

Tests für sichere und nicht wiederholte Fortschrittsausgabe, chronologisch letzte Fehler sowie Token-Erneuerung, unveränderte Dateiprüfung, Versionswechsel und widerrufene Freigaben bestehen zusammen mit den bisherigen Setup-/Signierbuild-Tests unter `go test -race`. Der Windows-amd64-Build besteht. Unsignierter Kandidat: `/private/tmp/qdt-setup-progress-unsigned.exe`, SHA-256 `973ca65e217d7550b90ecf1221c68f07faf63612f8e2cd9d6fee601f9a412d3c`.

Die Optimierung wurde anschließend signiert und aktiviert. Authenticode-, CRL- und Zeitstempelprüfung bestehen. Aktuell produktiv ist `/opt/rmm-go-trial/setup-95406d1cf91b25ea.exe`, 7.362.784 Bytes, SHA-256 `95406d1cf91b25eaeaab97e9481ae6b3cb82063364344536b1ef570f50935f9c`. Rückrollskript: `/var/backups/qdt-setup-progress-20261028-1793215822957/rollback.sh`. Es stellt die vorherige Diagnoseversion wieder her.

Erneut wurden Upload-Hash, Lesbarkeit für den Dienstbenutzer, geladene Prozessumgebung und HTTP-401-Antworten auf lokale und öffentliche Installer-Abfragen geprüft. Der Installer-Dienst wurde gezielt neu gestartet; Haupt-API und nginx blieben aktiv. Eine echte Windows-Installation wurde nicht ausgeführt. Zum Nutzen der Optimierung muss die personalisierte Setup-EXE erneut im RMM heruntergeladen werden.

## Verfeinerung: Downloadanzeige und begrenzte Ausgabewartezeit

Der Download zeigt alle vier MiB die übertragene Datenmenge; nach erfolgreicher Größen- und Hashprüfung bestätigt er die Gesamtmenge. Die Anzeige funktioniert ohne Content-Length und gibt ausschließlich Zahlen und feste Meldungen aus. Ein Paket über 64 MiB wird mit einer eigenen Meldung abgelehnt, ohne Wiederholung oder Ausführung.

Für den Agent-Installer setzt Setup `exec.Cmd.WaitDelay` auf fünf Sekunden. Das begrenzt das zusätzliche Warten auf offene Ausgabekanäle nach Prozessende oder Kontextabbruch; es verkürzt nicht die eigentliche Installationsfrist. Wenn ein Unterprozess die Ausgabe offen hält, erscheint eine eigene Meldung mit dem Hinweis, vor einem weiteren Versuch Dienst und RMM-Status zu prüfen. Setup beendet dabei nicht pauschal Dienste oder andere Prozesse und wiederholt keine Registrierung.

Die gesamte Setup-/Signierbuild-Testsuite besteht unter `go test -race`. Zusätzlich geprüft: Ausgabeintervalle ohne Rohdaten, übergroßes HTTP-Paket ohne Wiederholung sowie ein tatsächlich gestarteter Unterprozess mit geerbten Ausgabekanälen. Der Windows-amd64-Build besteht. Unsignierter Kandidat: `/private/tmp/qdt-setup-refined-unsigned.exe`, SHA-256 `e961a167104db8cf4c069a1c1a7f1320794eaded6d3172aabd0d8c6751baa786`.

Die Verfeinerung wurde signiert, einschließlich Authenticode-, CRL- und Zeitstempelprüfung, und aktiviert. Aktuell produktive Datei: `/opt/rmm-go-trial/setup-0be2ab4f78079d18.exe`, 7.364.832 Bytes, SHA-256 `0be2ab4f78079d18a1b132f51b61d8dd279e67d2cc1db88e6b2fcccda26f9c32`. Rückrollskript: `/var/backups/qdt-setup-refined-20261028-1793216084098/rollback.sh` (vorherige Fortschrittsversion).

Upload-Hash, Lesbarkeit durch den Dienstbenutzer, aktive Prozesswerte und lokale/öffentliche HTTP-401-Antworten wurden erneut geprüft. Installer, Haupt-API und nginx sind aktiv. Eine echte Windows-Installation und ein zusätzlicher authentifizierter Download wurden nicht ausgeführt. Vorhandene Setup-Kopien bleiben unverändert; neue Downloads verwenden die verfeinerte Version.
