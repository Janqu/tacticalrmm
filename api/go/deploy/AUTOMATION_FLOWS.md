# Automations-Flows

Unter **Automationen → Flows** kann ein Techniker eine Vorlage öffnen, Zielgeräte auswählen und die Schritte verbinden. Entwürfe lassen sich speichern. Erst „Veröffentlichen“ gibt eine Version für die ausgewählten Geräte frei. „Starten“ testet diese Version auf einzelnen Geräten. „Aktivieren“ schaltet ihren Zeitplan, Alarm oder Webhook ein.

Vorlagen gibt es für Speicherplatz, ausgefallene Windows-Dienste, Skriptfehler, Speicherplatz mit E-Mail-Eskalation, Skriptfehler mit E-Mail, eine tägliche Nachprüfung, ein Webhook-Ticket und eine manuell gestartete Technikeraufgabe. Alarmvorlagen beginnen bewusst ohne Check-ID: zuerst ein Zielgerät wählen, dann im markierten Start-Schritt einen vorhandenen Check auswählen. Bei Vorlagen mit Nachprüfung wird derselbe Check automatisch übernommen; er kann dort anschließend geändert werden. Ohne gültige Check- oder Aufgaben-ID weist der Designer vor der Prüfung und Veröffentlichung auf den betroffenen Schritt hin.

## Beispiel für wenig freien Speicher

1. „Festplatte voll“ auswählen und einen bestehenden Speicherplatz-Check des Zielgeräts zuordnen.
2. Die Vorlage verbindet Nachprüfung, Bedingung und Ticket bereits. Bei Bedarf kann eine Benachrichtigung ergänzt werden.
3. Version veröffentlichen und zunächst manuell starten. In „Läufe“ stehen das Ergebnis der Nachprüfung und die Ticketnummer.

Das Laufwerk und seine Schwellwerte stammen aus dem zugewiesenen Check. Die Vorlage löscht keine Dateien. Bei mehreren Zielgeräten muss der Check für jedes Gerät wirksam sein. Ein Skript-Check kann einen Flow über seinen überwachten Fehlerzustand starten. Bestehende Skript- und Befehlsaufgaben lassen sich als manueller Technikerschritt einbinden. Der Techniker öffnet die Geräteaufgabe und bestätigt das Ergebnis im Flow.

## Schrittweiser Testlauf

Nach der Veröffentlichung im Tab „Ausführung“ ein Zielgerät wählen, „Schrittweise debuggen“ aktivieren und den Lauf starten. Der Lauf hält nach jedem abgeschlossenen Schritt an. Die Liste zeigt Status, Meldung und Ausgaben; „Nächsten Schritt ausführen“ gibt genau den angezeigten Schritt frei. Ein Warte- oder Techniker-Schritt bleibt bis zum Zeitablauf beziehungsweise zur Bestätigung in seinem eigenen Zustand. „Lauf abbrechen“ beendet auch eine Debug-Pause. Der Modus ist auf ein Gerät pro Lauf begrenzt und führt die Schritte tatsächlich aus, einschließlich Tickets, Benachrichtigungen und Geräteaktionen.

## Betrieb

Migrationen `072_automation_flows.sql`, `073_automation_flow_debug.sql`, `074_automation_flow_intent.sql`, `078_automation_flow_queue.sql` und `079_automation_flow_pause_request.sql` vor der Aktivierung über das bestehende Datenbank-Upgrade anwenden. `QDT_AUTOMATION_FLOWS_ENABLED=true` schaltet die Routen und die Verarbeitung ein. Bei getrennten API-Diensten brauchen auch der Check-Callback und der Prozess mit aktivierten Hintergrundworkern die Einstellung. Standardwert ist `false`. Der Reverse Proxy muss die authentifizierten Flow- und Lauf-Routen sowie für eingehende Webhooks den Webhook-Endpunkt an die zuständige API leiten.

Geräteaktionen benötigen einen Agenten mit Flow-Protokoll 1. Der Worker fragt die Fähigkeiten vor dem ersten Schritt ab. Nachprüfungen unterstützen lokale Laufwerke und Windows-Dienste. Eine Dienstaktion benötigt einen wirksamen Windows-Dienstcheck. Für Benachrichtigungen muss die jeweils vorhandene E-Mail- oder Matrix-Zustellung aktiviert und eingerichtet sein.

Webhook-Aufrufe verwenden `POST /automation/flows/{id}/webhook/` mit `Authorization: Bearer <Token>`, `Idempotency-Key` und JSON mit `agent_id` und `input`. Die veröffentlichte Version legt erlaubte Geräte und Eingabefelder fest. Der Token wird bei der Veröffentlichung einmal angezeigt. Deaktivieren beendet die Annahme. Eine weitere Veröffentlichung ersetzt den Schlüssel.

Wartezeiten, Versionen und Schrittergebnisse liegen in PostgreSQL. Läuft auf einem Gerät bereits ein Flow, wartet ein neuer Lauf („Wartet“) und startet automatisch, sobald der laufende Flow endet, längstens 24 Stunden lang. Ein Offline-Gerät hält einen Lauf erst bei einem Geräteschritt an, also bei einer Nachprüfung oder Dienstaktion. Im Wartungsmodus oder bei geänderter Zuordnung wird der Lauf angehalten. `POST /automation/flow-runs/{id}/pause/` pausiert einen anstehenden Schritt sofort oder fordert bei einem laufenden Schritt die Pause vor dem nächsten an. Der aktuelle Schritt wird abgeschlossen und sein Ergebnis gespeichert. `continue/` setzt den pausierten Lauf fort. Die Pause belegt den Geräteplatz und verfällt nach 24 Stunden. Technikerschritte und Debug-Pausen verfallen ebenfalls nach 24 Stunden. Bei einer verloren gegangenen Bestätigung fragt der Worker den gespeicherten Agentenbeleg ab. Bleibt das Ergebnis unklar, endet der Lauf mit „Unklar“. Ein Abbruch während einer externen Aktion hält die nachfolgenden Schritte an.

