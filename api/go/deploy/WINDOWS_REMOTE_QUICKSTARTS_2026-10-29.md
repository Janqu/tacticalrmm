# Windows Remote Desktop: Schnellstarts, 29. Oktober 2026

API und Oberfläche sind auf `rmm.q-dt.de` veröffentlicht. Signierung,
Agenteninstallation und native Windows-Werkzeugprüfung stehen noch aus.
Der produktive Windows-Agent wurde noch nicht ersetzt.

Der Windows-Viewer bietet unter **Schnellstarts** 15 feste Werkzeuge:
Task-Manager, Systemsteuerung, Regedit, Geräte-Manager, Ereignisanzeige, Dienste,
Computerverwaltung, Datenträgerverwaltung, Ressourcenmonitor, Systeminformationen,
Systemeigenschaften, Netzwerkverbindungen, Programme und Features,
Windows-Einstellungen und Explorer.

Der vorhandene, autorisierte `shortcut`-Kanal transportiert feste
`windows_*`-Kennungen. API und Agent prüfen die Liste unabhängig. Die API prüft
weiterhin Eingaberechte und Gerätezugriff und protokolliert den Aufruf im
Remote-Audit. Eine UUID ordnet Rückmeldungen der jeweiligen Startanforderung zu;
verspätete Antworten bestätigen keinen nachfolgenden Aufruf. Ein Timeout löst
keinen automatischen Neuversuch aus. Ältere Agenten melden `windows_tools` nicht
und erhalten deaktivierte Schaltflächen.

Der Agent verwendet `WTSQueryUserToken` für die tatsächlich betrachtete Sitzung,
weist SYSTEM als Benutzeridentität zurück und startet nur festgelegte
Windows-Programme mit dem Benutzerkontext und dessen Umgebung. Normale
Windows-UAC bleibt erhalten. Der Start blockiert keine Desktop-Eingaben.
Die Rückmeldung bestätigt die Startanforderung, keine sichtbare GUI.

`cmd/remote-desktop` stellt nur Vorabprüfung, Sitzungstickets und den
Desktop-WebSocket bereit. Es bindet ausschließlich an `127.0.0.1:18088`, nutzt
die bestehenden Datenbank-/NATS-Zugänge und startet keine Hintergrundaufträge.
Bei der Veröffentlichung müssen diese drei HTTP-Pfade und der zugehörige
WebSocket gemeinsam zum Prozess führen, da die Sitzungstickets prozesslokal sind.
Andere API-Pfade und die unveröffentlichten Account-Änderungen bleiben außerhalb
dieses Prozesses. Die vorhandenen Remote-Datei-/Terminalpfade bleiben unverändert.

## Agentenstand und SAS-Korrektur

Der auf ADM1NPL4C3 vorhandene, veröffentlichte qdt17-Agent hat SHA-256
`f188f0fd0820535600b874978da45497a4502d4c640439667e4144b3078d28b5`.
Sein eingefrorener Veröffentlichungsquellstand vom 28. Oktober enthält die
separat auf BinectPost getestete SAS-Konsolenkorrektur nicht. Eine identische
Versionsbezeichnung allein belegt diese Korrektur deshalb nicht.

Der Kandidat `2.11.1-qdt17-tools1` basiert auf dem eingefrorenen qdt17-Stand und
ergänzt ausschließlich den Werkzeugstart und den direkten Dienstaufruf von
`SendSAS` für die aktive Konsole. Der RDP-SAS-Pfad bleibt unverändert.

Artefakte: `/private/tmp/qdt-windows-tools-20261029/`.
Die dortige `build-verification.json` enthält Prüfsummen und Änderungsumfang.
Die gemeinsame Signierdatei ist `sign-client.command`; die PIN wird mit
`osslsigncode -askpass` ausschließlich lokal eingegeben. Sie prüft vorab den
Buildhash und überschreibt keine vorhandene signierte Datei.

Der API-Kandidat basiert ebenfalls auf dem eingefrorenen qdt17-Quellstand mit
gezielt ergänztem Desktop-Endpunkt und Protokolländerungen. Den vollständigen
aktuellen API-/Frontend-Arbeitsstand nicht pauschal veröffentlichen.

Der eingefrorene Produktionsstand hat kein `Token.SetupOnly` und die Datenbank
keine Spalte `knox_authtoken.setup_only`. Im Produktionskandidaten entfällt
deshalb ausschließlich diese zusätzliche SQL-Bedingung in
`remoteSessionPrincipal`; Digest, Benutzerbindung, Ablauf, Rollen- und
Geräteberechtigungen bleiben geprüft. Der aktuelle Entwicklungsstand mit
Setup-Tokens behält seine zusätzliche Bedingung. Es gab keine Schemaänderung.

## Veröffentlichung

- Frontend: `/var/www/rmm/releases/qdt-windows-tools-20261029-74711c32dd`.
- Grundlage: `qdt-documentation-word-20261029`; bestehende Dateien erhalten,
  Hauptmodule mit `tools1-` für den Browsercache kopiert, ausschließlich der
  TakeControl-Inhalt erweitert. Dokumentations- und Ticketseiten geprüft.
- Live-Modul `tools1-patch17-3y_eNs95.js`, SHA-256
  `4b0e7a52cb2f5c1b7ac2d6583fe73d1d4eb6fbda1214f8defbd3005430284db1`.
- Dienst: `rmm-go-remote-desktop.service`, Port `127.0.0.1:18088`, Binärdatei
  `/opt/rmm-go-trial/remote-desktop-api`, SHA-256
  `66b0323ac8059a5caf364a8cad7350fb91bdbb7ad0593745d37375d890de97e8`.
- Rückfall: `/var/backups/qdt-windows-tools-20261029-74711c32dd/rollback.sh`.
  Stellt beide nginx-Konfigurationen zurück und beendet den zusätzlichen Dienst.
- Live-Prüfung auf ADM1NPL4C3: Vorabprüfung, WebSocket-Verbindung, Sitzungsauswahl,
  Desktop-Helper und Bildübertragung erfolgreich; Testverbindung beendet.
  Schnellstarts beim alten Agenten erwartungsgemäß deaktiviert.

## Prüfung

- 71 Frontendtests bestanden, einschließlich Verbindungswechsel, Rechte,
  fehlender Agentenfähigkeit, Doppelaufruf, Timeout und verspäteter Antworten.
- TypeScript und Vite-Produktionsbuild bestanden.
- Portable Remote-Agententests bestanden; Windows-Agent und Windows-Testprogramm
  wurden erfolgreich kreuzkompiliert. Kein nativer Windows-Testlauf ausgeführt.
- API-Tests für feste Werkzeuge, Vorgangs-IDs, Authentifizierung, begrenzte
  Endpunkte und Remote-Eingaberechte bestanden.
- Browserprüfung des tatsächlichen Viewers mit simuliertem Agenten: Leiste,
  Werkzeuge und bestätigte Startanforderung sichtbar. Kein Kunden-PC verbunden.

Nach lokaler Signierung zuerst gezielt auf ADM1NPL4C3 prüfen. Signatur und
Programmdateihash vor dem Austausch prüfen, bisherige Datei sichern und auf
das tatsächliche Ende des bisherigen Dienstprozesses warten. Eine aktive
Fernsteuerung endet durch den Agentenaustausch. Keine Änderung am globalen
Agentenkanal und kein Fleet-Rollout ohne entsprechenden Auftrag.
