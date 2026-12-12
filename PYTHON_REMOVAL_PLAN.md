# Python schrittweise ablösen

Fortschreibung 28.10.2026: Der produktive RMM-Python-Betrieb wurde abgeschaltet
und die venv aus dem aktiven Pfad archiviert. Aktuelle Nachweise und
Wiederherstellung: [Abschlussprotokoll](api/go/deploy/PYTHON_RETIREMENT_2026-10-28.md).
Die nachfolgenden Punkte beschreiben den historischen Plan vom 16.10.2026.

Stand: 16.10.2026. Plan aus drei unabhängigen, lesenden Audits; keine Produktionsänderung.

## Ziel und Grenzen

Serverbetrieb, Einrichtung, Updates, Wiederherstellung und Hintergrundjobs ohne Python.
Agent-URLs, vorhandene Token, Kundendaten und ausdrücklich gewünschte Python-Skripte
auf Endgeräten bleiben kompatibel. MeshCentral-Abschaltung war ein separates Vorhaben (abgeschlossen 13.12.2026).

Repositories:
- Backend: `/Users/jqueisser/Projekte/tacticalrmm` (Go derzeit `api/go`).
- Frontend: `/Users/jqueisser/Projekte/tacticalrmm-web` (vom Nutzer bestätigter neuer Pfad).
- Agent: `/Users/jqueisser/Projekte/rmmagent`.

Die laufende Repository-Aufteilung vor Codeänderungen abstimmen. Vorhandene
uncommittete Änderungen nicht überschreiben oder pauschal mit deployen.

## Gesicherter Stand / offene Nachweise

- Alle 17 v3-Routenmuster und das v4-Chocoresult-Muster haben lokale Go-Gegenstücke.
  Referenzen: `api/tacticalrmm/apiv3/urls.py`, `api/go/internal/httpapi/server.go`,
  `agent_callbacks.go`, `agent_enrollment.go`, `agent_history_callback.go`,
  `check_runner_results.go`, `task_runner.go`, `winupdate_callbacks.go`.
- Go-Runtime-Image und native Jobs existieren bereits.
- Produktionsnotizen widersprechen sich: `api/go/deploy/PYTHON_MESH_RETIREMENT.md`
  meldet Cutover, `PYTHON_REMAINDER_2026-10-06.md` einen offenen Übergang.
  Keine dieser Angaben ersetzt eine neue Live-Prüfung. SSH zuletzt: publickey denied.
- Normale grüne Go-Tests schließen übersprungene PostgreSQL-Integrationstests nicht ein.

## Arbeitspakete und Reihenfolge

| Phase | Arbeit | Freigabekriterium |
|---|---|---|
| 0 – Betriebsaufnahme | Nach SSH-Freigabe Units, Timer, Cron, Reverse-Proxy-Routen, Binary-Hashes und Queue-Owner lesend erfassen; tatsächliche Report-/Digest-Nutzung prüfen. Quellstand dem Release zuordnen. | Aktuelle, widerspruchsfreie Betriebsübersicht und definierter Rollbackstand. |
| 1 – Wiederherstellbarkeit | Python-Aufrufe in `backup.sh`, `restore.sh`, `update.sh`, `install.sh`, `troubleshoot_server.sh` ersetzen oder alte Einstiegspunkte klar sperren. Vollständigen Produktions-Migrationsweg festlegen. | Backup auf isoliertem System erfolgreich ohne Python zurückgespielt; Daten, Token und Anmeldung geprüft. |
| 2 – Callback-Parität | Disposable PostgreSQL-Tests tatsächlich aktivieren; reale Payloads repräsentativer alter/neuer Agents testen. | Check-in, Konfiguration, Software, Checks, Tasks, Skriptergebnisse, Windows Update, Choco und Enrollment erfolgreich; negative Autorisierungstests bestanden. |
| 3 – Jobs und Funktionslücken | Genutzte Python-Jobs Go-Ownern zuordnen, Inventar-Digest-Timer bei Bedarf ergänzen, aktive Reportvorlagen migrieren. | Kein genutzter Job ohne Ersatz; kein doppelter Produzent; Ausgaben fachlich geprüft. |
| 4 – Kontrollierter Cutover | Routen in kleinen Gruppen umschalten, anschließend Scheduler-Übergabe gemäß Runbook. Fehlerquote, Latenz und Agent-Aktivität gegen Baseline beobachten. | Keine ausgefallenen Callbacks, verlorenen Ergebnisse oder doppelten Benachrichtigungen; Rückschaltung erprobt. |
| 5 – Abschalten und beobachten | Python-Dienste stoppen/deaktivieren, Installation zunächst behalten. Tägliche und wöchentliche relevante Jobzyklen abdecken. | Vollständiger beobachteter Betriebszyklus; seltene Aufgaben gezielt nachgewiesen. |
| 6 – Entfernen | Erst nach Freigabe venv und nicht benötigte Dienste entfernen; System-Python nicht pauschal deinstallieren. | Betriebs-/Restorepfad bleibt funktionsfähig; systemd-Guards funktionieren auch ohne alte Units. |

Phasen 1–3 können als getrennte Codeaufgaben parallel laufen. Phase 4 hängt von
allen Freigaben ab. Keine pauschale Zeit- oder Prozentzusage ohne diese Nachweise.

## Konkrete erste Umsetzungspakete

0. **Repository-/Frontend-Abgleich:** Im neuen `tacticalrmm-web` sind laut Audit
   die vorherigen Manifest-/Token-UI-Änderungen nicht vorhanden:
   `InstallAgent.vue` fragt keine Installer-Artefakte ab, `AgentDownload.vue`
   zeigt keinen separaten Token, der neue Release-UI-Test fehlt und die vom Go-
   Backend nicht unterstützte generierte EXE bleibt auswählbar. Vor jedem
   gemeinsamen Release die übertragenen Stände abgleichen; keine vollständige
   alte Datei über neue Änderungen kopieren. Backend-/Frontend-Vertrag testen.
1. **Operations:** Go-basierter Backup/Restore-Pfad und Migrationen.
   `cmd/upgrade-database` ist bisher Compose-spezifisch und enumeriert Migrationen;
   nicht ungeprüft als vollständigen Bare-metal-Migrator einsetzen. Backup-
   Migrationen und die neue, ungeprüfte SNMP-Migration separat behandeln.
2. **Callbacks:** Tests mit `TRMM_STATUS_TEST_POSTGRES`,
   `TRMM_ENROLLMENT_TEST_POSTGRES`, `TRMM_TASKRUNNER_TEST_POSTGRES`,
   `TRMM_CHECK_RESULTS_TEST_POSTGRES`, `TRMM_REPORT_TEST_POSTGRES` und
   `TRMM_CALLBACK_TEST_DSN` in einer isolierten Testumgebung ausführen.
3. **Scheduler:** Nutzung des täglichen Inventory-Digest prüfen; Go-Funktion
   `inventory-due-digest` existiert, nativer Timer fehlt im derzeitigen Runbook.
4. **Features:** Server-Skriptausführung, `/ws/trmmcli/` und freie Legacy-Reports
   liefern teilweise bewusst 501. Nutzung erheben; entweder sicher getrennten
   Ersatz implementieren oder explizite Stilllegungsentscheidung einholen.
   Keine Shell mit den Secrets des API-Prozesses bereitstellen.

## Kompatibilität und Sicherheit

- `authtoken_token` und `accounts_user` sind weiterhin Go-Abhängigkeiten. Nicht
  wegen Django-Herkunft löschen. Keine flächendeckende Tokenrotation nötig.
- Go prüft die Bindung zwischen URL-Agent und authentifiziertem Agent strenger.
  Sicherheitsprüfung nicht für vermeintliche Parität abschwächen.
- Große Skriptausgaben prüfen: Go-History-Callbacks haben ein 4-MiB-Limit;
  unbekannte Felder können abgewiesen werden.
- OIDC/SSO ist bereits Go-nativ; echte IdP-/MFA-/Rollenabläufe trotzdem testen.
- Benutzerdefinierte Python-Skripte auf Endgeräten sind kein Backend-Python.

## Installer – paralleles, getrenntes Vorhaben

Vorhandene Fyne-GUI und einfache CLI im Agent wiederverwenden. Offen sind:
Runtime-Auswahl GUI/TUI/Silent, verdeckte CLI-Eingabe, sichere Tokenübergabe ohne
argv, späte Rechteanfrage, eindeutige Abbruchcodes und serverbestätigter Online-Status.
Aktuelle `qdti1`-Tokens sind stateless und bis zum Ablauf wiederverwendbar;
kurzlebige Einmalcodes benötigen atomaren Verbrauch, Missbrauchsschutz und sichere
Retry-Semantik. Kunden-/Standortnamen müssen autorisiert zurückgegeben werden.
Bestehende Installation nicht still löschen oder einem anderen Kunden zuordnen.

Die Manifest-/Installer-Änderungen sind lokal vorbereitet, nicht produktiv
freigegeben. Kein Beleg dafür, dass GUI/TUI/Einmalcode-Konzept bereits fertig ist.

## Cutover und Rollback

Runbook: `api/go/deploy/NATIVE-SCHEDULER-HANDOVER.md`.
Beat stoppen; aktive/reservierte/geplante Celery-Aufgaben und Broker-Queue/unacked
prüfen und auslaufen lassen. **Kein Queue-Purge.** Erst dann zuständige Go-Jobs
aktivieren. Matrix, Backup, Policy und andere bestehende Worker nicht doppeln.

Ein Dry-run ist nicht zwangsläufig netzwerkfrei: `remove-orphaned-tasks` fragt
Agents auch im Dry-run nach Tasks. Solche Abfragen kontrolliert durchführen.

Bei Regression Go-Produzenten stoppen und laufende Jobs beenden lassen, danach
vorherige Routen, Binaries, Units und Konfiguration wiederherstellen. Unklar
zugestellte Aktionen vor Wiederholung abgleichen. Schemaänderungen nicht blind
rückwärts ausführen; aktuelle Daten und Token erhalten.

Keine Datenbank-Retention/Löschung als Nebenwirkung der Python-Ablösung aktivieren.
Die nativen systemd-Guards erwarten derzeit Celery/Beat ausdrücklich `inactive`;
vor endgültigem Entfernen ihrer Unit-Dateien anpassen und testen.
