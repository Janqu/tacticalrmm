# Remote Background: Prozesse und Windows-Dienste

Stand 28. Oktober 2026. Umsetzung im Schwesterprojekt `/Users/jqueisser/Projekte/tacticalrmm-web`. Die Änderungen wurden nach den unten dokumentierten lokalen Prüfungen produktiv ausgerollt; Details und Rollback stehen im letzten Abschnitt. Backend, Berechtigungen und installierte Agenten wurden nicht geändert.

## Verhalten

- Der Prozessmonitor verwendet die PID als stabilen Zeilenschlüssel. Live-Abfragen pausieren bei einem anderen Remote-Background-Tab oder verborgenem Browserfenster. Bei Rückkehr wird aktualisiert, sofern der Benutzer die Live-Aktualisierung nicht selbst angehalten hat. Bereits gestartete Abfragen werden nicht abgebrochen. Nach Navigieren weg kann eine verspätete Metadatenantwort keinen neuen Polling-Timer starten.
- Prozesslisten bleiben auch bei fehlgeschlagenem Laden der Hardware-Metadaten bedienbar. Eine manuelle Aktualisierung und der letzte erfolgreiche Aktualisierungszeitpunkt sind sichtbar. Ein Ladefehler hält die automatische Aktualisierung an und erhält die zuletzt geladene Liste. Dadurch entstehen bei einem unerreichbaren Agenten keine wiederholten Fehlerbenachrichtigungen im Zwei-Sekunden-Takt.
- Prozessende verlangt eine Bestätigung mit Name und PID. Der vorhandene Dialog rendert den Namen als Text. Aktionen nach dem Unmount und parallele Anfragen während einer laufenden Aktion werden verhindert.
- Dienste lassen sich lokal nach „Alle Dienste“, „Laufend“ und „Beendet“ filtern, ohne zusätzliche Agentenanfragen. Zeilenschlüssel ist der interne Dienstname. Zeitpunkt und Fehler der Aktualisierung sind sichtbar; verspätete Antworten nach Unmount werden verworfen.
- Im Dienstdetail sind Aktions- und Speicherknöpfe während einer laufenden Anfrage deaktiviert. Zusätzliche Aufrufe werden abgefangen, Fehler angezeigt und die Bedienung anschließend wieder freigegeben. Ein fehlgeschlagener Starttyp-Wechsel schließt den Dialog nicht als Erfolg.
- Die beiden API-Leser für Prozesse und Dienste reichen Fehler an ihre vorhandenen Aufrufer weiter, statt eine erfolgreiche Antwort mit `undefined` zu simulieren. Die Geräteplattform wird nach dem Laden der Identität vom Server übernommen.
- Der gemeinsame Menübaustein nutzt für Tabellen einen spaltenfreien Template-Anker und Vue-Teleport. Er hält die zeilenweiten Kontextmenüs funktionsfähig, ohne eine unsichtbare Zusatzspalte zu reservieren. Die Tabellenvariante wird von Prozess-, Dienst- und Agententabelle verwendet; sonstige Menüaufrufe behalten ihren bisherigen Wrapper.

## Prüfung und Grenzen

Die bestehenden Remote-Background-, Dateiübertragungs- und Remote-Control-Tests und die neuen Regressionstests bestehen. TypeScript-Prüfung, Frontend-Produktionsbuild und `git diff --check` bestanden. Die neuen Tests liegen in `tests/remoteBackgroundManagers.test.mjs`; der bestehende Harness berücksichtigt jetzt die Sichtbarkeit des Dokuments.

Browserprüfung ausschließlich mit simulierten Antworten: Prozessbestätigung öffnen/abbrechen, Dienststatusfilter, Fehlerrückmeldung bei Aktualisierung und rechte Maustaste auf Dienstzeilen. Die X-Positionen der sechs Dienstspalten stimmen nach der Menükorrektur exakt mit den Überschriften überein. Es wurden keine echten Prozesse beendet, Dienste geändert oder Geräteaktionen ausgelöst.

Vorschaubild mit klar gekennzeichneten Testdaten: `/Users/jqueisser/.codex/visualizations/2026/10/28/01a18394-e0f7-7f21-af92-1d079133511e/remote-background-preview.png`.

Für eine spätere Ausrollung die bestehenden produktiven Frontend-Anpassungen erhalten: Der lokale Gesamtbuild enthält zusätzlich noch nicht ausgerollte Account-Sicherheitsänderungen, die eine passende API/Migration voraussetzen. Den gesamten lokalen Build daher nicht als isolierte Remote-Background-Änderung veröffentlichen. Die übrigen lokalen Änderungen wurden nicht zurückgesetzt.

## Weitere Werkzeuge

Ebenfalls lokal umgesetzt und noch nicht ausgerollt:

- Terminal: Die Ansicht wartet auf bestätigte, unterstützte Shell-Einstellungen, bevor sie das Terminal erstellt. Fehlgeschlagene Einstellungsabfragen lassen sich erneut prüfen; veraltete Antworten werden ignoriert. Das Terminal zeigt den Verbindungsstatus sowie „Trennen“, „Verbindung abbrechen“ und „Neu verbinden“. Aufbau und erster bestätigter Output haben eine gemeinsame Frist von 20 Sekunden. Schließen, Fehler, Timeout und reguläres Sitzungsende räumen Watcher, Eingabehandler, Timer und Socket auf. Neuverbinden geschieht nur manuell mit neuer Sitzungs-ID; Eingaben werden nicht wiederholt. Bisherige Ausgabe bleibt beim manuellen Neuverbinden erhalten.
- Dateiverwaltung: Zusätzliche Ordneraktualisierung unter Beibehaltung der aktuellen Seite. Neue Ordnerabfragen und Unmount brechen vorherige HTTP-Leseabfragen ab; deren AbortSignal wird als Axios-Konfiguration statt als Queryparameter übertragen. Abfragen nach Unmount werden verhindert. Upload-Wiederaufnahme, deren Abbruchlogik und Schreibfreigaben bleiben erhalten.
- Ereignisprotokoll: Nur die neueste Anfrage darf Ergebnisse, Fehler oder Ladezustand aktualisieren. Nach Log-/Zeitraumwechsel wird die vorherige Liste geleert, damit keine Daten des falschen Protokolls angezeigt werden. Fehler und letzter erfolgreicher Stand sind sichtbar. Die Auswahl der drei Protokolle bildet eine gemeinsame Radiogruppe; vollständige Meldungen sind auch per Tastatur erreichbar. Sortierung verwendet die vorhandene Zeitspalte statt einer nicht existierenden Record-Spalte.
- Registry: Nur die aktuelle Schlüsselauswahl oder Pfadnavigation darf Werte ersetzen; verspätete Antworten nach Navigation/Unmount werden verworfen. Auch die initiale Root-Antwort überschreibt keine inzwischen ausgewählte Ansicht. Fehler beim Lesen und Schreiben sind sichtbar. Fehlgeschlagene Schlüssel-Löschung wird durch den API-Leser nicht länger als Erfolg verschluckt. Die Oberfläche entfernt dabei keine Knoten als vermeintlich erfolgreich gelöscht. Vorhandene Bestätigungen, Typvalidierung und Backend-Berechtigungen bleiben erhalten.

Neue funktionale Tests in `tests/remoteBackgroundTools.test.mjs` führen die TypeScript-kompilierten Komponenten mit simulierten APIs und WebSockets aus. Sie prüfen unter anderem Konkurrenz zwischen Registry-Auswahl und direkter Navigation, fehlgeschlagene Löschung, Terminal-Timeout, spätes Öffnen nach Abbruch und manuelles Neuverbinden ohne Befehlswiederholung. Die Dateibrowser-Tests prüfen zusätzlich abgebrochene Ordnerabfragen. Relevante bestehende Remote-Control-/Transfer-/UI-Tests, TypeScript-Prüfung und Gesamtbuild bestanden.

Browserprüfung ausschließlich mit simulierten Antworten: vollständige Ereignismeldung, Registry-Werte und deren Fehlerrückmeldung, Dateiliste/Aktualisierung und Terminal-Trennen/Neuverbinden. Vorschaubild: `/Users/jqueisser/.codex/visualizations/2026/10/28/01a18394-e0f7-7f21-af92-1d079133511e/remote-background-terminal-preview.png`. Keine echten Terminalbefehle, Dateiübertragungen oder Registry-Änderungen wurden ausgeführt.

## Verfeinerung der Registry-Aktionen

Wertdialoge merken sich den beim Öffnen gewählten Registry-Pfad. Löschen, Umbenennen, Ändern und Anlegen verwenden diesen Pfad auch nach einem Ansichtswechsel. Das Anlegen über das Kontextmenü eines anderen Baumknotens verändert den angezeigten Pfad nicht mehr. Änderungen an bestehenden Werten bleiben Änderungen, auch wenn der ursprüngliche Wert inzwischen nicht mehr in der sichtbaren Tabelle steht.

Verspätete Schreibantworten verändern keine neuere Werteliste und beenden deren Ladeanzeige nicht. Ein eigener Schreibstatus verhindert parallele Wertaktionen, selbst wenn eine zwischenzeitliche Leseabfrage fertig wird. Erfolgreiche Schlüssel-Löschung entfernt den betreffenden Baumknoten, lässt aber eine inzwischen gewählte Ansicht bestehen; ohne Ansichtswechsel wird das Nachladen des Elternschlüssels abgewartet.

Drei zusätzliche Regressionstests decken Dialogpfade, vier verzögerte Wertaktionen und Schlüssel-Löschung während Navigation ab. Die relevante Suite umfasst jetzt 123 bestandene Tests; TypeScript-Prüfung, Produktionsbuild und `git diff --check` bestanden. Der Build meldet weiterhin große Bundles. Keine erneute Browserprüfung und keine echten Registry-Schreibzugriffe für diese Verfeinerung. Weiterhin nur lokal umgesetzt.

## UI-Verfeinerung

RemoteBackground verwendet für Flächen und Navigation die bestehenden Themenvariablen, lesbarere Geräte-Metadaten und eine Kopfzeile, die bei langen Namen schrumpfen kann. Die Werkzeugnavigation hat Tab-/Panel-Zuordnungen, ausgewählten Zustand, sichtbaren Tastaturfokus und Bedienung mit Pfeiltasten, Pos1 und Ende. Ein Regressionstest prüft Wechsel, Umlauf und besuchte Tabs.

Prozess-, Dienst- und Ereigniswerkzeug haben einheitliche, umbrechende Werkzeugleisten und beschriftete Suchfelder, die auf schmalen Fenstern die verfügbare Breite verwenden. Prozessintervall und Ressourcenzahlen sind kompakter angeordnet; die Tagesauswahl und Anzahl der Ereignisse stehen in derselben Werkzeugleiste. Dienstsymbol und vollständiger Anzeigename werden in einer Zeile dargestellt. API-Aufrufe und Geräteaktionen bleiben unverändert.

124 relevante Tests, TypeScript-Prüfung, Produktionsbuild und Diff-Prüfung bestanden. Browserprüfung mit simulierten Daten: Prozessansicht, Tastaturwechsel zum Ereignisprotokoll, Ereigniswerkzeug bei 390 Pixel Breite und Dienstansicht im dunklen Schema. Vorschau: `/Users/jqueisser/.codex/visualizations/2026/10/28/01a18394-e0f7-7f21-af92-1d079133511e/remote-background-ui-refined.png`. Keine echten Geräteaktionen. Weiterhin nicht deployt.

## Registry-Oberfläche und Wertdialog

Der Registry-Editor hat eine beschriftete Pfadleiste mit Öffnen und Werte-Aktualisierung, einen Ladehinweis und getrennte Überschriften für Schlüssel und Werte. Auf schmalen Fenstern stehen Baum und Tabelle untereinander. Die bisherigen hellen Hover-Overlays und das erzwungene Überlaufen der Tabelle entfallen; lange Namen bleiben über ihren Titel lesbar. Leere Wertnamen erscheinen als `(Standard)`. Schlüssel sind als Schaltflächen auswählbar, Werte lassen sich mit Enter bearbeiten.

Der Wertdialog zeigt Zielpfad, Registry-Typ und beschriftete Felder. Er passt in schmale Fenster und verwendet den tatsächlichen Schreibstatus des Elternbausteins. Das bisherige `await emit()` wartete nicht auf den API-Aufruf und schloss den Dialog auch bei Fehlern. Jetzt schließt nur der Elternbaustein nach erfolgreichem Speichern; bei Fehler bleiben Dialog und Eingabe erhalten. API-Fehler und vorhandene numerische Validierungsfehler sind im Dialog sichtbar. Bestehende namenlose Standardwerte können bearbeitet werden, ohne dass die Namenspflicht für neue Werte entfällt. Die numerischen Grenzen und das bestehende Serialisierungsverhalten bleiben erhalten.

127 relevante Tests, TypeScript-Prüfung, Produktionsbuild und Diff-Prüfung bestanden. Drei zusätzliche Regressionstests prüfen Dialogübergabe, numerische Validierung und Wiederholung nach einem Speicherfehler. Browserprüfung mit ausschließlich simulierten Antworten: Auswahl eines Schlüssels, Bearbeitung per Enter, erhaltene Eingabe nach Schreibfehler und sichtbarer DWORD-Grenzwertfehler. Bei 390 Pixeln sind die beiden Bereiche gestapelt, die Dokumentbreite bleibt 390 Pixel und der Dialog ist etwa 344 Pixel breit. Vorschau: `/Users/jqueisser/.codex/visualizations/2026/10/28/01a18394-e0f7-7f21-af92-1d079133511e/registry-ui-refined.png`. Keine echten Registry-Schreibzugriffe; weiterhin nicht deployt.

## Produktiv ausgerollt

Am 28. Oktober 2026 auf ausdrücklichen Deployment-Auftrag ausgerollt. Die früheren Hinweise „nicht deployt“ dokumentieren den jeweiligen Zwischenstand.

Da der lokale Gesamtbuild weitere, noch nicht ausgerollte Account-Änderungen enthält, wurde ein isolierter Einstieg für das bestehende Remote-Background-Fenster gebaut. Quellen und reproduzierbare Build-/Deployment-Werkzeuge liegen unter `api/go/deploy/remote-background/`. Die vorhandene URL `/remotebackground/:agent_id` liefert über eine eigene Nginx-Location diesen Einstieg aus. Er verwendet die bestehenden Auth-Store-, Axios-, Theme-, Dialog- und Fehlerprotokollierungsbausteine. Dashboard, Login und alle vorhandenen Frontend-Dateien wurden bytegleich übernommen. Es wurden keine API-Binärdateien, Agenten oder Datenbankmigrationen ausgerollt.

- Vorher: `/var/www/rmm/releases/qdt-web-offline-removal-20261028-1793209487577`
- Aktiv: `/var/www/rmm/releases/qdt-web-remote-background-20261028-1793218729413`
- Sicherung/Rollback: `/var/backups/qdt-web-remote-background-20261028-1793218729413/rollback.sh`
- Archiv SHA-256: `b349cde5fc7aa73c573954f46e0635af792ce5d1014bedaa5efa986d562af41c`
- Nginx-Konfiguration: `/etc/nginx/sites-enabled/frontend.conf`
- Neue Dateien liegen ausschließlich im Release-Unterverzeichnis `remote-background/`.

Build-Modulprüfung: einzige enthaltene Ansicht ist `RemoteBackground.vue`, keine Account-Oberflächen. Zusätzlich zu den 127 relevanten Frontend-Tests bestehen zwei Routertests für bestehende Anmeldung, Loginweiterleitung, Dashboardrückkehr und abgelaufene Sitzungen sowie zwei Tests für die öffentliche Umschaltprüfung. Browserprüfung am tatsächlich gebauten Artefakt mit simulierten Antworten: Registry-Auswahl, Wertdialog, keine JavaScript-Fehler und Weiterleitung zum vorhandenen Login ohne Anmeldung.

Die erste Umschaltung wurde automatisch zurückgerollt, weil der sofortige öffentliche Abruf noch durch einen alten Nginx-Worker beantwortet wurde. Die Verifikation wartet jetzt höchstens 20 Abrufe mit jeweils 250 ms Abstand auf den erwarteten Seitenhash und akzeptiert dabei niemals den alten Stand. Beim zweiten Durchlauf bestanden Nginx-Konfigurationstest, öffentlicher Seitenhash und alle 18 Artefakthashes. Die öffentliche Startseite, `env-config.js`, Tickets und Dokumentation entsprechen weiterhin exakt dem vorherigen Release. `nginx`, `rmm-go-trial` und `rmm-go-installer` sind aktiv; `VERIFIED` liegt im Sicherungsverzeichnis. Öffentliche Browserprüfung des neuen Einstiegs ohne Anmeldung führt erfolgreich auf das bestehende `/login`.

Keine echten Registry-Schreibzugriffe, Prozess-/Dienstaktionen oder Terminalbefehle zur Deploymentprüfung ausgeführt. Bereits geöffnete Remote-Background-Fenster müssen neu geladen oder geöffnet werden.
