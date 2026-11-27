# RMM-Tickets und Automationsoberfläche — 18.11.2026

Veröffentlicht: Webrelease `qdt-rmm-tickets-20261118`. Bestehende Alarmvorlagen
bleiben unverändert; die drei neuen Optionen sind standardmäßig ausgeschaltet.

## Bedienung

Unter **Alarmvorlagen → Vorlage bearbeiten → Alert Actions → Automatische
Service-Desk-Tickets** lassen sich Tickets für fehlgeschlagene Prüfungen,
fehlgeschlagene automatische Aufgaben und nicht erreichbare Geräte getrennt
aktivieren. Die vorhandene Zuordnung der Vorlage über Richtlinie, Standort,
Kunde und Standard bleibt maßgeblich. Ausgeschlossene Geräte, deaktivierte
Vorlagen, Wartungsmodus und pausierte Alarme werden berücksichtigt.

Für „Festplatte voll“ eine Speicherplatzprüfung mit passenden Grenzen für den
freien Speicher und gewünschter Fehleranzahl verwenden und in ihrer wirksamen
Alarmvorlage **Bei fehlgeschlagenen Prüfungen** einschalten. Dashboard-, E-Mail-
oder Skriptaktionen müssen dafür nicht zusätzlich aktiviert sein. Ein bereits
offener Alarm erhält beim nächsten fehlerhaften Prüfergebnis ein Ticket.

Skriptprüfungen verwenden ihre konfigurierten Rückgabecodes. Beispielsweise kann
ein PowerShell-Prüfskript einen relevanten Zustand beschreiben und `exit 1`
zurückgeben. Ein als Erfolg konfigurierter Rückgabecode löst kein Ticket aus.
Für automatische Aufgaben gilt die entsprechende zweite Ticket-Option. Freie
manuelle Skriptläufe erzeugen dadurch nicht automatisch Tickets.

Pro Alarmvorfall wird genau ein internes Incident-Ticket mit Kunde, Standort,
Gerät, Schweregrad und Prüfergebnis angelegt. Bei Skripten/Aufgaben werden
Ausgabe und Fehlerausgabe begrenzt übernommen. Die Tickets sind nicht im
Kundenportal veröffentlicht; es wird keine Nachricht verschickt. Wiederholte
Meldungen desselben Vorfalls duplizieren das Ticket nicht. Ein neuer Vorfall nach
Entwarnung kann ein neues Ticket erzeugen. Entwarnung erzeugt eine einmalige
interne Notiz und erhöht die Ticketversion; Technikerstatus und Abschluss bleiben
unverändert. Die Incident-Verknüpfung bleibt auch nach Löschung alter Alarme
erhalten. Gelöschte Tickets werden für denselben Alarm nicht neu angelegt.

## Umsetzung und Prüfung

Migration `071_service_rmm_tickets.sql` ergänzt drei explizite Opt-in-Felder an
Alarmvorlagen und die eindeutige Alarm-/Ticket-Verknüpfung. Sie ist im
Upgrade-Werkzeug und im Fresh-Install-Compose registriert. Der bereits im
Upgrade-Katalog vorhandene Mount für `070_service_device_sessions.sql` wurde
ebenfalls im Compose ergänzt.

Prüfergebnis, Alarm, Ticket und Audit werden in derselben Datenbanktransaktion
gespeichert. Die bestehende Agent-Authentifizierung bestimmt das Gerät; Skripte
können weder Kundenzuordnung noch Standort als freie Ticketparameter einschleusen.
Eine Zeilensperre auf dem Alarm serialisiert die Deduplizierung. Die Vorlage wird
über den vorhandenen Resolver gewählt. Bestehende Benachrichtigungen und
Remediation-Aktionen bleiben unabhängig davon erhalten.

Erfolgreich geprüft wurden:

- PostgreSQL mit echter Callback-Authentifizierung: Grenzwertfehler ohne
  Dashboard-/Mailaktionen → ein Ticket; Wiederholung → kein Duplikat;
  Entwarnung → genau eine interne Notiz und kein automatischer Abschluss.
- Vollständige Service-Desk-Datenbanktests einschließlich Kunden-/Gerätebindung,
  Wartung, Snooze, neuen Vorfällen, Skriptausgaben und fremden Agenten.
- Race-Detector, Upgrade-/Compose-Vertrag und eingeschränkte API-Routen.
- Vorprüfung auf privatem Serverport mit drei bestehenden Agent-Zugangsdaten:
  Konfiguration und Prüfintervall lesbar; fremde Callback-Geräte abgewiesen.
- Frontend-TypeScript, Produktionsbuilds und gesamte Node-Testsuite, einschließlich
  der 18 neuen Verhaltenstests aus der separat angeforderten UI-Review.
- Öffentliche Abnahme von 270 Haupt-Webdateien, Service-Desk-Einstiegspunkten und
  Assets. Neue Vorlagenfelder wurden mit einer inaktiven, anschließend wieder
  gelöschten Testvorlage gespeichert und gelesen. Kein Kundenticket wurde angelegt.

Die separat geprüften UI-Korrekturen betreffen sechs Komponenten: richtige
Zielwerte und Schreibsperren bei Automationsschaltern; Schutz vor verspäteten
Richtlinienantworten; bearbeitbare Skriptargumente, Umgebungsvariablen und eigene
Empfänger über vorhandene TagsInput-Felder; sichtbare Start-/Testfehler;
Speichersperre und Wiederholen bei nicht geladenem Skriptcode; Berücksichtigung
ungespeicherter Metadaten sowie vertikale Anordnung des unteren Richtlinienbereichs.

## Produktiver Stand

Nur die Callback-API wurde über ein zusätzliches systemd-Drop-in auf
`/opt/rmm-go-trial/callback-api-rmm-tickets-20261118` umgestellt. Sie beruht auf
dem kompatiblen, eingefrorenen Installer-Quellstand mit gezielt übernommenen
Ticket-Hooks. Ihre Router-Freigabe umfasst Agent-Callbacks und Alarmvorlagen;
andere Benutzer- und Service-Desk-Routen bleiben dort gesperrt. nginx leitet nur
Liste und numerische Detailpfade der Alarmvorlagen zusätzlich an diese API.

Die beiden bestehenden Jobs `agent-availability` und `resolve-alerts` verwenden
über eigene Drop-ins `/opt/rmm-go-trial/ticket-jobs-20261118`. Ihre Timer wurden
wiederhergestellt. Haupt-API, Installer, Service-Desk-API, Agent-Update-Jobs,
Portal-Konfiguration und Agent-Kanal qdt18 wurden per Hash erhalten. Die
Service-Desk-API lief ohne Neustart weiter.

Die bestehende Ticket-Tabelle gehört postgres, die RMM-Tabellen cetvwjar. Der
erste Versuch als Anwendungsrolle scheiterte an der Fremdschlüsselberechtigung
und wurde vollständig zurückgerollt. Die additive Migration wurde danach mit
dem bestehenden Tabellenbesitzer ausgeführt; nur die neue Verknüpfungstabelle
erhielt den Anwendungs-Owner. Bestehende Zugriffsrechte wurden nicht erweitert.

- Stage, Manifest und exakter API-Quellstand:
  `/var/tmp/qdt-rmm-tickets-20261118/` auf SSH-Host `rmm`.
- Sicherung und Abnahme:
  `/var/backups/qdt-rmm-tickets-20261118/{state.json,acceptance.json,VERIFIED}`.
- Rückfall: `python3 /var/tmp/qdt-rmm-tickets-20261118/deploy.py rollback`.
  Stellt vorherige Callback-API, Jobzuordnung, Proxy und Web wieder her. Additive
  Schemaänderungen und bereits erzeugte Tickets bleiben erhalten.
- Automatischer Rückfalltimer `qdt-rmm-tickets-rollback-v2.timer`: gestoppt nach
  erfolgreicher Abnahme. Lokaler Testcontainer gestoppt.
- Der eigene, gestoppte qdt18-Inno-Baucontainer wurde nach Abschluss entfernt;
  fertige signierte Artefakte bleiben erhalten. Freier Serverplatz danach 6,7 GB.

## Microsoft-Anmeldung: offene Mandantenprüfung

Der Nutzer meldete „Hierauf haben Sie keinen Zugriff“. Der automatische
Registrierungsassistent verwendet Azure CLI mit `--use-device-code`. Dieser
Flow kann durch Conditional Access blockiert werden; die konkrete Richtlinie
ist ohne Fehlercode/Entra-Anmeldeereignis nicht bestätigt. Der Dialog enthält
jetzt eine gezielte Diagnosehilfe und verweist auf die vorhandene manuelle
Anwendungsanbindung. Keine Mandantenrichtlinie oder Microsoft-Zugangsdaten wurden
geändert. Fehlercode, Uhrzeit und betroffener Login wurden beim Nutzer angefragt.

Es fand keine neue visuelle Prüfung in einem angemeldeten Live-Browser statt
(Browserprofil belegt). Keine Skripte wurden durch die UI-Review auf Geräten
gestartet, keine echten Datenträger gefüllt und kein realer Kundenfehler ausgelöst.
