# Begrenzte automatische Fehlerbehebung

Voraussetzung: Migration `migrations/005_task_dispatch.sql` und aktivierter
`QDT_TASK_DISPATCH_ENABLED=true` im nativen Go-API-Prozess. Vor dem neuen Binary
`deploy/remediation-limits.sql` anwenden. API und Aufgabenformular gemeinsam
aktualisieren; alte Python-Dispatcher dürfen nicht gleichzeitig ausführen.

Bei Aufgaben vom Typ „On check failure“ können die bestehende Skriptbibliothek
oder Befehle (z. B. ein gezielter Dienstneustart) verwendet werden. Neu sind
maximal 1–100 Ausführungen je Gerät/Aufgabe in rollierenden 24 Stunden,
0–1440 Minuten Abkühlzeit und ein tägliches UTC-Stundenfenster. Standard:
eine Ausführung in 24 Stunden, 30 Minuten Abkühlzeit, Fenster 0–24.
Fenster über Mitternacht sind erlaubt; gleiche Start-/Endstunde sperrt alles.

Ein Fehlerereignis erzeugt höchstens einen Ausführungsauftrag. Ein gezielter
Wiederholungscheck nach der bestätigten Aufgabenausführung prüft die Behebung;
ein Installer-/Skript-Exitcode allein beendet den Fehlerzustand nicht. Ein neuer Auftrag setzt ein neues Fehlerereignis
voraus. Aufträge außerhalb des Fensters, während Wartung, bei Offline-Geräten,
nach Erholung oder oberhalb der Limits werden nicht später nachgeholt.

Die Begrenzung wird in PostgreSQL pro Gerät/Aufgabe serialisiert. Bestätigte,
beanspruchte und unklare Zustellungen zählen zum Budget. Nur sicher noch nicht
veröffentlichte Nachrichten dürfen bis zu dreimal innerhalb der bisherigen
Zwei-Minuten-Frist erneut zugestellt werden. Unklare Zustellungen werden nie
wiederholt. Der Verlauf im Aufgabenformular zeigt die letzten 50 Aufträge,
Sperrgründe und ob der Worker aktiviert ist, beschränkt auf sichtbare Geräte.

Keine pauschalen Löschskripte werden angelegt. Speicherbereinigung benötigt eine
explizit konfigurierte Aufgabe mit festgelegten Pfaden und Aufbewahrung.

## Zentrale Monitoringübersicht (28. Oktober 2026)

Unter **Aktivität → Zentrale Auftragsverwaltung → Automatische Fehlerbehebung**
stehen nun die vorhandenen Fehlerbehebungsaufträge geräteübergreifend bereit.
Die Übersicht zeigt den Aufgabennamen, Zustellstatus und Sperrgrund sowie den
aktuellen Status des zugehörigen Checks mit dessen eigener Prüfzeit. Die
Prüfzeit kann vor dem Auftrag liegen oder bereits zu einem späteren Fehlerereignis
gehören. Der Checkstatus ist daher ausdrücklich eine Momentaufnahme, kein
Nachweis der Aufgabenausführung oder ihrer Wirkung.

`GET /operations/?kind=remediation&limit=100` und
`GET /operations/remediation/<id>/` benötigen `can_list_autotasks` oder
`can_manage_autotasks`. Geräte-/Kunden-/Standortrechte werden wie bei den übrigen
Aufträgen angewendet. Installer- und Agentenkonten sind ausgeschlossen. Es werden
weder Skriptinhalte noch Check-Standardausgaben zurückgegeben. Ein fehlender
Checkbericht bleibt unbekannt. Ohne die optionale Dispatchtabelle ist die Liste
leer; eine unbekannte oder fremde Einzel-ID liefert 404.

`claimed` erscheint als beauftragt, `published` als ungeprüft und `uncertain`
weiterhin als unklar. Ein aktuell erfolgreicher Check beendet keinen dieser
Aufträge. Angenommene, aber unbestätigte Fehlerbehebungen bleiben im Filter für
offene/unklare Aufträge. Die Beobachtungsfrist beträgt vor der Beanspruchung die
bestehende zweiminütige Zustellfrist, danach 30 Minuten. Eine Überschreitung
löst keine Wiederholung aus. Sperrgründe bleiben auch bei überfälligen Aufträgen
sichtbar. Ein sicherer Abbruch dieser Aufgaben wird nicht angeboten.

Die erste reine Übersicht benötigte keine zusätzliche Migration oder Agentenänderung.
API und Frontend im Schwesterprojekt `tacticalrmm-web` müssen gemeinsam
veröffentlicht werden. Lokal geprüft: PostgreSQL-Integrationstests mit Race-Prüfung
für Gerätebereich, Rechte, Kontotypen, unbekannte IDs, Sortierung, Begrenzung,
Zustände und Schutz interner Ausgaben; drei funktionale Frontendtests,
TypeScript-Prüfung und Produktionsbuild (bestehende Bundlegrößenwarnung).
Keine produktive Aktivierung oder Fehlerbehebung auf echten
Geräten durch diese Änderung.

## Bestätigte Ausführung und zugeordnete Erfolgskontrolle

Die nächste Ausbaustufe benötigt **Migration 054_remediation_confirmation.sql**
und den aktualisierten Agenten. Alte Aufträge behalten `execution_protocol=0`;
sie erhalten nachträglich keinen Ausführungsnachweis. Neue Aufträge verwenden
`execution_protocol=1` und den Agentbefehl `remediate` mit ihrer Dispatch-ID.
Es gibt keinen Rückfall auf das unbestätigte `runtask`-Protokoll. Ein älterer
Agent führt den neuen Befehl nicht aus; die Übersicht behauptet keinen Erfolg.

Der Ablauf:

1. Der Agent beansprucht die ID über
   `POST /api/v3/<agentid>/remediation/<dispatch_id>/start/`.
   Die API sperrt Gerät und Auftrag und prüft Gerätebindung, aktuelle
   Check-/Aufgabenzuweisung, Aktivierung, Wartungsmodus, Fenster und Ablaufzeit.
   Ein erholter Check widerruft auch bereits veröffentlichte, noch ungestartete
   Aufträge. Frühere ungeklärte Ausführungen derselben Aufgabe sperren einen
   weiteren Start. Nur ein Aufrufer erhält die Aktionen. Eine verlorene
   Startantwort führt zu keiner Wiederholung.
2. Der gemeinsame Task-Executor führt die Aktionen aus. Ein früherer Fehler
   bleibt auch bei `continue_on_error` und später erfolgreichen Aktionen im
   Gesamt-Exitcode erhalten. Die Abschlussmeldung verwendet den bestehenden
   Taskrunner-Callback mit `X-QDT-Remediation-ID`. Abschlussnachweis und
   Aufgabenverlauf werden gemeinsam gespeichert. Identische Wiederholungen
   erzeugen keinen weiteren Verlauf; widersprüchliche Ergebnisse liefern 409.
3. Erst danach holt der Agent den einzelnen Check über
   `POST /api/v3/<agentid>/remediation/<dispatch_id>/check/` und führt ihn erneut
   aus. Ein eigener HTTP-Client versieht nur dieses Ergebnis mit der Auftrags-ID.
   Reguläre oder zuvor gestartete Checkläufe können den Auftrag nicht bestätigen.
   Die API bindet das Ergebnis an Gerät, Check, Auftrag und die abgerufene
   Checkkonfiguration einschließlich expandiertem Skript. Konfigurationsänderungen,
   verspätete Ergebnisse und Wiederholungen abgeschlossener Prüfungen werden
   abgewiesen. Der Dienstcheck führt im Prüfmodus keinen Dienststart aus.
4. Nur Abschluss mit Exitcode 0 **und** zugeordneter Checkstatus `passing` ergeben
   `succeeded`. Ein nicht erfolgreicher Check ergibt `not_recovered`, ein
   Aktionsfehler `failed`, auch wenn der Check danach erfolgreich ist. Ein
   fehlgeschlagener Nachcheck löst keinen weiteren Fehlerbehebungsauftrag aus.
   Ergebnis, Checkstatus und Zeitstempel bleiben am Auftrag gespeichert; spätere
   reguläre Checks überschreiben diesen Nachweis nicht.

Die Übersicht und der Aufgabenverlauf zeigen Startfreigabe, bestätigten Abschluss,
Exitcode und den zugeordneten Wiederholungscheck getrennt vom aktuellen Checkstatus.
`executing` erscheint als laufend und `verifying` als laufende Erfolgskontrolle.
Erst `succeeded` gilt als bestätigt abgeschlossen. Abgeschlossene und fehlgeschlagene
Ausführungen zählen weiterhin für Tageslimit und Abkühlzeit.

Die Summe der Aktions-Timeouts darf höchstens 24 Stunden betragen. Die
Bestätigungsfrist endet fünf Minuten nach dieser Summe. Nach dem Abschluss stehen
zehn Minuten zum Abruf des Nachchecks zur Verfügung; ab Abruf gilt dessen Timeout
(mindestens 60 Sekunden) plus zwei Minuten. Fristüberschreitungen werden `uncertain`;
sie beenden keinen noch laufenden Betriebssystemprozess und lösen keine erneute
Reparatur aus. Ohne Worker bleibt die Überschreitung zunächst als überfällig sichtbar.

Der Agent speichert Abschlussmeldungen jetzt im dauerhaften Ausgangspuffer
(siehe nächste Stufe). Reparaturaktionen werden nach einem Agentabsturz nicht
wiederholt. Bei Skriptchecks wird das konfigurierte Skript zur Zustandsprüfung
ausgeführt; dieses sollte dafür geeignet sein.

Vor Veröffentlichung Datenbank sichern, Migration 054 anwenden und API, Frontend
und Agenten koordiniert ausrollen. Die bestehenden Task-Dispatch- und Limitmigrationen
bleiben Voraussetzung. Der native Datenbank-Upgrader enthält Migration 054.
Diese Arbeit aktiviert keinen Worker und führt keine Reparatur auf verwalteten
Geräten aus.

### Prüfung dieser Stufe

- Gezielte PostgreSQL-Tests mit `-race`: einmalige und konkurrierende Starts,
  Gerätebindung, Ablauf und Wartung, atomarer Abschluss samt Aufgabenverlauf,
  identische/widersprüchliche Wiederholungen, reguläre gegenüber zugeordneten
  Checkmeldungen, erfolgreiche/fehlgeschlagene Aktionen und Checks, Konfigurationsdrift,
  Fristüberschreitung, Widerruf verspäteter Starts, unveränderliche Nachweise und
  weiterhin wirksame Budgets nach erfolgreicher Ausführung.
- Sechs Agententests mit `-race`: echte lokale Testkommandos, simulierte HTTP-Antworten,
  einmalige Ausführung bei verlorener Abschlussantwort, abgewiesene Starts,
  keine Prüfung vor akzeptiertem Abschluss, isolierte Korrelationsheader und
  Fehlererhaltung über mehrere Aktionen. Windows-amd64 und Linux-amd64 erfolgreich
  cross-kompiliert; kein echter Windows-Laufzeittest.
- Drei Frontendtests, TypeScript-Prüfung und Produktionsbuild bestanden.
  Die bestehende Bundlegrößenwarnung bleibt bestehen.
- Breite HTTP-API-/Upgrade-Prüfung: 764 erfolgreiche Tests, 86 übersprungene und
  zwei Fehler in unberührten Tests: `TestBackupRoutesDenySiteManagerPostgres`
  (Testwert überschreitet `varchar(48)`) und `TestRemotePermissionMigrationPostgres`
  (`cached plan must not change result type` nach wiederholter Migration).
  Der Datenbank-Upgrader besteht. Der gesamte Arbeitsstand ist daher nicht als
  vollständig grüne Testsuite zu verstehen.

Reproduzierbar im API-Modul gegen den isolierten PostgreSQL-Testport 55439:

```sh
TRMM_SCHEDULED_JOBS_TEST_POSTGRES=1 TRMM_TASK_DISPATCH_TEST_POSTGRES=1 go test -race ./internal/httpapi -run 'TestRemediationExecutionPostgres|TestRemediationOperationsPostgres|TestTaskDispatchPostgres|TestOperationPermissions' -count=1
```

Im Agentenmodul: `go test -race ./agent -run TestRemediation -count=1`.
Im Frontend: `node --test tests/operations.test.mjs`, `npx tsc --noEmit` und
`npx vite build`. Keine Tests gegen verwaltete Geräte und keine Veröffentlichung.

## Dauerhafter Agenten-Ausgangspuffer

Diese Stufe benötigt zusätzlich **056_remediation_outbox.sql**, die aktualisierte
API und den neuen Agenten. Die Migration ergänzt eine Prüfsumme für identische
Wiederholungen von Nachcheck-Meldungen und ist im nativen Upgrader enthalten.
Zuerst Datenbank und API aktualisieren, danach die Agenten. Eine neue Oberfläche
ist für diese Stufe nicht erforderlich.

Der Agent legt Aufträge unter
`<ProgramDir>/remediation-outbox/<Identitäts-Hash>/<Dispatch-ID>/record.json` ab.
Der Hash bindet den Puffer an Agenten-ID und API-Basis-URL. Bei Serverwechsel oder
erneuter Registrierung werden alte Meldungen nicht an die neue Identität gesendet.
Authentisierungstoken und Reparaturaktionen werden nicht im Puffer gespeichert.
Ergebnistext kann vertrauliche Inhalte enthalten: Verzeichnisse und Dateien sind
unter Unix auf 0700/0600 beschränkt; Windows verwendet die vorhandenen privaten
Agenten-ACLs für Dienstkonto, SYSTEM und Administratoren.

Der Puffer verwendet die vorhandenen atomaren Datei-, Synchronisations- und
plattformabhängigen Prozesssperren. Dateien werden vollständig geschrieben und
synchronisiert, bevor sie atomar ersetzt werden; Unix synchronisiert zusätzlich
die Verzeichniseinträge. Unter Windows hängt die Haltbarkeit bei Stromverlust
weiterhin vom Dateisystem ab. Pro Auftrag schützt eine Kernel-Sperre gegen
gleichzeitige Bearbeitung durch mehrere Agentenprozesse.

Der Ablauf wird vor jedem potenziell wiederholbaren Schritt gespeichert:

- `claimed`: lokaler Startmarker vor der einmaligen API-Startfreigabe und den
  Reparaturaktionen. Ein solcher unterbrochener Auftrag wird niemals neu gestartet.
- `result`: vollständiger, unveränderlicher Abschlussbericht, vor dem ersten
  Versand gespeichert. Der Agent versucht die Zustellung zunächst bis zu dreimal.
- `check`: der Server hat den Abschluss ausdrücklich bestätigt; der einzelne
  Nachcheck steht noch aus. Ein noch nie beanspruchter Nachcheck darf auch nach
  einem längeren Neustart erstmals frisch abgerufen werden.
- `checking`: Marker vor der tatsächlichen Checkausführung. Fehlt nach einem
  Absturz dessen vollständiges Ergebnis, wird auch ein Skriptcheck nicht erneut
  ausgeführt.
- `check_result`: vollständiges Check-Ergebnis vor dem ersten HTTP-Versand.
  Nach einem Neustart wird nur diese Meldung erneut gesendet, nicht der Check.
- `done`: nach ausdrücklichem HTTP-200- plus JSON-`"ok"`-Nachweis bleibt eine
  kompakte Abschlussmarke erhalten; Ergebnistexte werden aus der Datei entfernt.
  Verspätete RPC-Dubletten können dadurch keine neue Reparatur starten.
- `blocked`: unvollständige Ausführung oder dauerhafte Ablehnung (HTTP 400/409/422).
  Der Puffer behält vorhandene Ergebnisse und den Sperrgrund zur Klärung.

Der Wiederzustellungs-Worker startet mit dem RPC-Dienst und prüft den Puffer
sofort sowie alle 30 Sekunden. Netzwerk-, Server- und vorübergehende
Authentisierungsfehler lassen die Meldungen zur erneuten Zustellung stehen.
Beschädigte, fremde, übergroße oder verlinkte Journale werden abgewiesen und
nicht überschrieben. Ein Journal ist auf 32 MiB begrenzt. Ohne beschreibbaren,
privaten Puffer darf keine Reparatur beginnen. Erfolgsmarken und gesperrte
Aufträge werden nicht automatisch gelöscht.

Die API akzeptiert einen verspäteten Abschluss auch nach Beobachtungsfrist oder
Neustart, sofern die ursprüngliche Startfreigabe gespeichert ist und der Auftrag
noch ausgeführt oder ungeklärt ist. Ein abgebrochener oder administrativ beendeter
Auftrag wird nicht wieder geöffnet. Der Bestätigungszeitpunkt ist der Empfang
auf dem Server. Ein zwischenzeitlich neueres Aufgabenergebnis einschließlich
Collectorwert und Alarmzustand bleibt erhalten; der gepufferte Abschluss wird
trotzdem am Auftrag und einmalig im Verlauf gespeichert.

Identische, bereits bestätigte Nachcheck-Meldungen erhalten erneut `"ok"`, ohne
den aktuellen Checkstatus, Checkverlauf oder Alarme zu ändern. Abweichende
Wiederholungen werden abgewiesen. Ein bereits erfasster, aber erst nach Ablauf
der Prüfzeit eingehender Nachcheck darf keine veralteten Messwerte als aktuellen
Gerätezustand eintragen und bleibt gesperrt. Ein erstmaliger, noch nicht
beanspruchter Nachcheck nach verspätetem Abschluss prüft hingegen den frischen
Zustand nach dem Wiederanlauf.

Ein Absturz **vor** der vollständigen Speicherung eines Abschlusses kann dessen
Ergebnis weiterhin ungeklärt lassen. Die Reparatur wird dann aus Sicherheitsgründen
nicht erneut ausgeführt. Gesperrte oder beschädigte Journale benötigen eine
administrative Klärung; ihr Löschen ist kein sicherer Wiederholungsmechanismus.

Prüfung: 15 gezielte Agententests mit Race-Prüfung, darunter echter Prozessabbruch
nach dauerhafter Speicherung, Wiederanlauf mit neuem Agentenobjekt, unveränderte
Wiederzustellung von Abschluss- und Skriptcheck-Ergebnissen, explizite Bestätigung,
einmalige Reparatur und Checkausführung, Prozesssperre, Identitätswechsel und
Dateikorruption. PostgreSQL-Tests mit Race-Prüfung bestätigen verspätete Abschlüsse,
identische Nachcheck-Dubletten ohne veränderten Livezustand und den Schutz neuerer
Aufgabenergebnisse. Die reguläre API-/Upgrade-Suite und die gezielten alten
Taskrunner-Tests bestehen. Keine Ausführung auf verwalteten Geräten oder Veröffentlichung.

Abschließender Stand: 829 Agententests und 752 reguläre API-/Upgrade-Tests
mit Race-Prüfung bestanden; die gezielten PostgreSQL-Integrationstests bestehen
zusätzlich. Der endgültige Agent wurde erfolgreich für Windows-amd64 und
Linux-amd64 cross-kompiliert. Kein echter Windows-Laufzeit- oder Stromausfalltest.

## Übersicht und gezielte Wiederzustellung

Unter **Aktivität → Zentrale Auftragsverwaltung → Zustellpuffer** werden die
zuletzt gemeldeten Pufferstände angezeigt. Filter unterscheiden gepufferte bzw.
ungeklärte, gesperrte bzw. beschädigte und alle gemeldeten Einträge. Suche nach
Gerät, Agenten-ID oder `remediation-<ID>` grenzt die Anzeige ein. Angezeigt werden
Phase, Sperr-/Fehlergrund, gezählte Zustellversuche, letzter Versuch und der
Zeitpunkt des letzten empfangenen Status. Ältere Journale ohne Zähler zeigen
„Unbekannt“; es werden keine historischen Versuche geschätzt.

Voraussetzung dieser Stufe: **057_remediation_outbox_status.sql**, neue API,
Agenten und Frontend. Der native Upgrader enthält Migration 057. Sie speichert
ausschließlich eine begrenzte Statusprojektion pro Gerät und Dispatch-ID. Die
Migrationen 054/056 und die vorherigen Voraussetzungen bleiben erforderlich.
Vor einem Rollout Datenbank sichern und Datenbank/API vor den Agenten aktualisieren.
Diese Arbeit enthält keine Veröffentlichung und keinen Eingriff in verwaltete Geräte.

Ein separater Agentenworker meldet den Status sofort nach Dienststart und alle
30 Sekunden. Lange Zustellungen oder Skriptchecks halten die Statusmeldung nicht
auf; ein gesperrter Eintrag erscheint als beschäftigt und kann nicht parallel
erneut gesendet werden. Die Meldung enthält weder Ergebnistexte noch Skripte,
lokale Pfade oder Zugangsdaten. Laufende und ungeklärte Einträge werden gegenüber
Abschlussmarken bevorzugt; pro Meldung gelten höchstens 200 Einträge und ein
sichtbarer Kürzungshinweis.

Die zentrale Liste liest den gespeicherten Serverstand und kontaktiert nicht beim
Öffnen die gesamte Flotte. Nach zwei Minuten ohne Statusmeldung wird ein Eintrag
als veraltet markiert und die Wiederzustellung gesperrt. **Agentstatus abrufen**
liest genau diesen Auftrag live. Fehlende Meldungen und gekürzte Listen beweisen
keinen leeren Puffer; nicht erneut enthaltene Einträge werden nicht automatisch
als zugestellt bewertet. Ein gezielter Abruf kann dagegen „nicht mehr im lokalen
Puffer“ bestätigen. Alte oder nicht erreichbare Agenten lassen den bisherigen,
datierten Stand bestehen. Eine gespeicherte Abschlussmarke ist keine neue
Erfolgskontrolle des aktuellen Gerätezustands.

Für Lesen und Statusabruf gelten `can_list_autotasks` oder
`can_manage_autotasks` sowie die bestehenden Geräte-/Kunden-/Standortrechte.
Erneutes Senden benötigt `can_manage_autotasks`, einen frischen Stand und einen
passenden Serverauftrag. Installer- und Agentenkonten können die Bedienendpunkte
auch mit zu weiten Rollen nicht verwenden. Verwaiste lokale Meldungen bleiben zur
Diagnose sichtbar; fehlt der zugehörige Serverauftrag, gibt es keine Wiederzustellung.
Die Agenten-Statusmeldung selbst benötigt die gerätegebundene Agentenanmeldung.

**Abschluss erneut senden** bzw. **Prüfmeldung erneut senden** bindet den gewählten
Auftrag an dessen aktuelle Journalrevision. Der Agent prüft ID, Aufgabe und Revision
unter derselben Prozesssperre wie der Zustellworker. Ein inzwischen veränderter,
beschäftigter, unvollständiger oder beschädigter Eintrag wird abgelehnt. Jede
gespeicherte Zustellprobe zählt als Versuch und erhält eine neue Revision; alte
Bildschirmstände können nicht versehentlich einen anderen Bericht senden.

Der manuelle Versand überträgt genau eine vorhandene Meldung. Er ruft weder die
Reparaturaktionen noch einen Nachcheck auf und stellt keine neue Startfreigabe
aus. Vorhandene API-Konflikte, Prüffristen, Konfigurationsbindung und Idempotenz
bleiben erhalten. Nach bestätigtem Abschluss kann ein noch nie ausgeführter
Nachcheck später im regulären Worker folgen. Ein unterbrochener Nachcheck ohne
vollständigen Bericht wird auch über diese Oberfläche nicht wiederholt. Nach
einer Ablehnung bleiben gespeicherte Daten und Sperrgrund erhalten; es gibt keine
Schaltfläche zum Löschen des Journals, Freischalten unklarer Ausführungen oder
erneuten Starten der Reparatur.

Der Bedienwunsch wird vor Versand im Audit-Protokoll mit Benutzer, Gerät,
Dispatch-ID, Revision und Meldungsart gespeichert. Das Protokoll beschreibt die
angeforderte Wiederzustellung und behauptet keinen Ausführungserfolg. Eine verlorene
Antwort löst keinen zweiten Bedienauftrag aus; zuerst den Agentstatus erneut abrufen.

| Methode | Route | Wirkung |
| --- | --- | --- |
| GET | `/operations/remediation-outbox/?phase=pending&q=...` | Sichtbare, gespeicherte Statusprojektionen; `phase=blocked/all` verfügbar |
| POST | `/agents/<agent_id>/remediation-outbox/<dispatch_id>/refresh/` | Genau einen bekannten Auftrag beim Agenten nachlesen |
| POST | `/agents/<agent_id>/remediation-outbox/<dispatch_id>/retry/` | Eine gespeicherte Meldung mit JSON-`revision` erneut senden |
| PATCH | `/api/v3/<agentid>/remediation-outbox/` | Authentisierte Agenten-Statusprojektion übernehmen |

Die native RPC-Schnittstelle verwendet `remediation_outbox_status` und
`remediation_outbox_retry`. Es werden keine freien Befehle oder Reportinhalte
vom Browser an den Agenten übertragen. Normale Statusmeldungen mit älterer
Journalrevision können einen neueren Wiederzustellungsstand nicht zurücksetzen.

Prüfung dieser Stufe: gezielte Agententests mit Race-Prüfung für Statusprojektion,
Datenschutz, Zähler, konkurrierende Zugriffe, alte Revisionen, unvollständige und
beschädigte Journale, Kürzung, unabhängigen Statusworker und exakt einmalige
Reparatur-/Checkausführung trotz manueller Wiederzustellung. PostgreSQL- und
lokale NATS-Integration prüfen Standortrechte, schreibgeschützte Rollen,
Installations-/Agentenkonten, Aktualität, Audit, gezielte RPC-Namen, veraltete
Statusmeldungen und unbekannte Aufträge. Zehn Frontendtests einschließlich der
bisherigen Auftragsübersicht sowie TypeScript und Produktionsbuild bestanden;
die bestehende Bundlegrößenwarnung bleibt bestehen. Vollständige Race-Prüfungen:
835 Agententests und 756 Tests in API/Upgrader bestanden; die gezielten
PostgreSQL-/NATS-Tests bestanden zusätzlich. Agententests für Windows/amd64 und
Linux/amd64 wurden erfolgreich querkompiliert. Kein Echtgerätetest.

## Automatische Warnungen bei Zustellproblemen

Migration **058_remediation_outbox_alerts.sql** ergänzt den bestehenden Statuspuffer
um den ersten serverseitigen Beobachtungszeitpunkt und eine dauerhafte Warnmarkierung.
Der native Upgrader und die Datenbankinitialisierung in Compose enthalten 057/058.
Datenbank vor der neuen API aktualisieren; Agent und Frontend verwenden weiterhin
das bereits vorhandene Statusprotokoll. Bestehende Einträge erhalten beim Upgrade
den Migrationszeitpunkt als erste Beobachtung; historische Pufferdauer wird nicht
geschätzt.

Der API-Monitor prüft beim Start und anschließend jede Minute. Er erzeugt nach
**15 Minuten** mit ungeklärtem Pufferzustand eine sichtbare `custom`-Warnung am
betroffenen Gerät. Zustellversuche, Revisionen, Phasenwechsel und Statusabrufe
setzen die Frist nicht zurück. Auch ein inzwischen veralteter Stand bleibt ein
ungeklärtes Zustellproblem und wird im Warntext ausdrücklich so bezeichnet.
Unvollständige, beschädigte oder beschäftigte Journale und explizit fehlende lokale
Einträge sind keine Zustellbestätigung. Ohne jemals empfangene Statusprojektion
kann dieser Monitor keinen lokalen Puffer erkennen.

Pro Gerät/Dispatch-ID wird höchstens **eine** Warnung erzeugt. Zeilensperre,
Warnmarkierung, Alarm und Benachrichtigungsaufträge werden in einer Transaktion
gespeichert. Wiederholte Monitorläufe, mehrere API-Prozesse und Neustarts erzeugen
keinen weiteren Alarm. Manuelles Schließen, Ausblenden, Stummschalten oder Löschen
wird respektiert; eine gelöschte Warnung wird für denselben Auftrag nicht neu erzeugt.
Ein offener Alarm erhält aktualisierten Status und Fehlergrund, ohne erneut eine
Benachrichtigung anzufordern. Im Wartungsmodus werden neue Warnungen unterdrückt;
nach dessen Ende gilt weiterhin die ursprüngliche Beobachtungsdauer.

Die vorhandene Alarmübersicht und deren Geräte-/Standortrechte gelten unverändert.
Aktivierte Matrix- und Push-Zustellung werden bei Anlage einmal angefordert und
verwenden ihre bestehenden deduplizierten Warteschlangen. Matrix berücksichtigt
Kanalzuordnung und Warnungsfilter; Push berücksichtigt die Rechte des Empfängers.
Es gibt keine zusätzlichen E-Mail-/SMS-Erinnerungen oder periodischen Wiederholungen.
`QDT_BACKGROUND_WORKERS_ENABLED=false` stoppt auch diesen Monitor. Er bleibt von
`QDT_TASK_DISPATCH_ENABLED` unabhängig, damit das Abschalten neuer Reparaturen
vorhandene Zustellprobleme nicht versteckt.

Nur ein ausdrücklich gemeldeter Zustand **done** schließt den offenen Alarm
automatisch; bei entsprechender Matrix-Konfiguration folgt einmalig die vorhandene
Entwarnung. Der Text bestätigt die Meldungszustellung, keinen neuen Gerätezustand.
Fehlende oder gekürzte Statusmeldungen, `absent` und ein wieder erfolgreicher
Monitoringcheck schließen die Zustellwarnung nicht. Der Warnungsmonitor sendet
keine Agentenbefehle und keine gespeicherten Ergebnisse erneut und legt keine
Task-/Check-Beziehung oder Alarmaktion an. Die gezielte Wiederzustellung bleibt
die bestehende bewusste Bedienaktion im Zustellpuffer.

Gezielte PostgreSQL-Tests prüfen Fristgrenze, Phasenwechsel, parallele Monitorläufe,
Neustart-Deduplizierung, Alarmauflösung/-löschung, Wartung, Standortrechte,
Matrix-/Push-Aufträge, unveränderte Reparaturwarteschlangen sowie atomaren Rollback
bei Benachrichtigungsfehlern. Es werden keine echten Benachrichtigungen versendet.
