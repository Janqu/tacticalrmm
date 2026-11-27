# Patchtransaktionen für Windows und Linux

Umsetzung vom 28. Oktober 2026 in `api/go`, dem Schwesterprojekt `rmmagent` und `tacticalrmm-web`. Anschließend auf ausdrücklichen Wunsch veröffentlicht; siehe [Deploymentprotokoll](PATCH_TRANSACTIONS_DEPLOY_2026-10-28.md). Agenten wurden aktualisiert, Betriebssystem-Patches wurden nicht freigegeben.

## Bedienung

Im Geräte-Tab **Updates** den Bestand prüfen, offene Updates auswählen und **Transaktionsvorschau** starten. Die Vorschau enthält die konkreten Versionen und zusätzlich aufgelöste Abhängigkeiten. Sie installiert keine Pakete und gilt 15 Minuten. **Freigeben und installieren** bestätigt die gespeicherte Prüfsumme dieses Plans. Windows-Lizenzbedingungen werden vollständig angezeigt und benötigen gegebenenfalls eine ausdrückliche Bestätigung.

Der Agent prüft den Plan vor der Installation erneut, meldet die Phasen Prüfung, Installation und Verifikation sowie ein begrenztes Protokoll. Erfolg setzt die Prüfung der tatsächlich installierten Versionen voraus. Die Oberfläche fragt laufende Aufträge alle drei Sekunden ab, pausiert bei verborgenem Browser und beendet Abfragen bei Kontaktfehlern oder Navigation. Der gespeicherte Verlauf bleibt ohne erfolgreichen Inventarscan erreichbar.

Bei einem unklaren Ergebnis wird der Installationsauftrag nicht erneut versendet. **Ergebnis prüfen** kontrolliert den installierten Zustand. Liegt auf dem Agenten noch eine ungestartete Vorschau vor, widerruft die Prüfung diese unter derselben Sperre wie den Start: Auch eine verspätete Startnachricht führt dann keine Installation mehr aus. Fehlen nach einer Agenten-Neuinstallation die Journaldaten ganz oder ist die Prüfung nicht eindeutig, bleibt der Lauf gesperrt und benötigt eine administrative Klärung.

## Native Umsetzung

- **Windows / WUA:** exakte Update-GUID und Revision, unveränderte Lizenzbedingungen, nativer Download und Installation. Globale und einzelne WUA-Installationsresultate sowie installierte Revisionen werden geprüft. Der Neustartstatus wird separat gelesen.
- **APT:** `apt-get --simulate` löst die Auswahl einschließlich Abhängigkeiten auf. Die vollständige freigegebene Paketmenge wird mit exakten Versionen installiert. Unmittelbar vor dpkg kontrolliert ein `Pre-Install-Pkgs`-Hook unter der APT-Sperre Ausgangsversionen und Name, Version sowie Architektur jedes tatsächlichen DEB-Archivs. Paketentfernungen, Downgrades und unfertige dpkg-Konfigurationen werden gesperrt. Vorhandene Konfigurationsdateien bleiben erhalten.
- **DNF4 / kompatibles YUM:** nutzt die installierte Python-DNF-API und die vorhandenen Distributionsvariablen, Quellen, Plugins und Metadaten. Auflösung ohne Paketentfernung und schwache Zusatzabhängigkeiten; gepinnte Versionen, keine Downgrades oder Neuinstallation derselben Version. RPM-Signaturen müssen vertrauenswürdig sein, Schlüssel werden nicht automatisch importiert. Ein zusätzlicher nativer `pre_transaction`-Hook prüft den Plan und den RPM-Datenbankstand unter der nativen Transaktionssperre. Der Hook meldet `dnf.exceptions.Error`, damit DNF den Abbruch nicht als gewöhnlichen Pluginfehler verschluckt.

Die Linux-Vorschau aktualisiert keinen Paketindex. Nicht mehr verfügbare Cache-Kandidaten führen zu einer sichtbaren Fehlermeldung. DNF5, APK, zypper, pacman und FreeBSD-pkg haben in dieser Stufe keinen neuen Installationspfad. DNF-Konstellationen mit mehreren installierten Versionen desselben Namens/Architekturpaars oder notwendigen Paketentfernungen werden konservativ gesperrt, einschließlich entsprechender Kerneltransaktionen.

Ein Paketmanagerlauf ist **kein atomarer System-Rollback**. Native Fehler können teilweise installierte Pakete hinterlassen; die Ergebnisliste zeigt den ermittelten Zustand. Es gibt keinen automatischen Rechnerneustart. Laufende native Installer werden bei einem Web-Timeout oder beim Schließen des Tabs nicht beendet.

## Speicherung und Berechtigungen

Migration **053_patch_transactions.sql** ist in Compose-Neuinitialisierung und Datenbank-Upgrade einschließlich Spaltentypprüfung eingebunden. Sie ergänzt Plan, Bericht, Freigebenden, Lizenzbestätigung, Ablaufzeit und Agentensequenz in `qdt_patch_run`. Eine partielle eindeutige Datenbankregel erlaubt pro Gerät nur einen laufenden oder unklaren Auftrag. Freigabe und Audit werden atomar gespeichert, bevor der Server einmalig `patchrun_start` sendet. Alte Berichte können neuere Ergebnisse oder einen abgeschlossenen Status nicht zurücksetzen.

Die Agentenfunktionen `patchrun_preview`, `patchrun_start`, `patchrun_status` und `patchrun_reconcile` verwenden den vorhandenen MessagePack-Agentenbus. Der Agent schreibt vor der Ausführung ein synchronisiertes Journal unter `<ProgramDir>/patch-runs`. Eine bereits gestartete oder widerrufene ID kann nie erneut installieren; nach einem Neustart wird ein nicht mehr laufender In-Prozess-Auftrag als unklar behandelt. Das Journal bleibt erhalten. Vorschauen sind auf 100 gewählte Updates, 500 tatsächliche Änderungen und 700 KB Plan einschließlich vollständiger Lizenztexte begrenzt; zu große Pläne müssen in kleinere Auswahlen aufgeteilt werden.

Alle folgenden Routen verwenden Anmeldung, `can_manage_winupdates` und den vorhandenen Geräte-/Kundenbereich:

| Methode | Route | Wirkung |
| --- | --- | --- |
| GET / POST | `/agents/:agent_id/patch-runs/` | Verlauf / Vorschau |
| GET | `/agents/:agent_id/patch-runs/:run_id/` | Gespeicherten bzw. beim Agenten abgefragten Status lesen |
| POST | `/agents/:agent_id/patch-runs/:run_id/approve/` | Gespeicherten Plan einmalig freigeben |
| POST | `/agents/:agent_id/patch-runs/:run_id/reconcile/` | Unklaren Zustand prüfen oder ungestartete Freigabe widerrufen |

Die bisherigen manuellen Installationsschaltflächen führen jetzt zur Transaktionsvorschau. Die vorhandenen zeitgesteuerten Windows-Richtlinien und die alte Installations-API bleiben als separater Bestandsablauf erhalten; sie verwenden diese neue Vorschau nicht. Der gemeinsame Agenten-Installationsschutz verhindert konkurrierende Legacy-/Transaktionsinstallationen im selben Agentenprozess.

## Verifikation

- Agententests mit isolierten Kommandos und Go-Race-Prüfung: Freigabe nur bei richtiger Prüfsumme und gültiger Vorschau, Versionsdrift, Wiederholungen, Neustart/Reconciliation, Widerruf verspäteter Starts, Abhängigkeiten und Parserfehler.
- Echte APT-Transaktion im wegwerfbaren Debian-Container: Version 1 → 2 plus neue Abhängigkeit, keine Installation durch Vorschau, native Installation und Nachprüfung, Ablehnung fremder DEBs und veränderter Ausgangsversionen durch den tatsächlichen Hook.
- Echte DNF **4.23.0**-Transaktion im selben wegwerfbaren Container mit lokaler RPM-Datenbank: signierte RPMs, neue Abhängigkeit, Ablehnung veränderter Pläne und eines entfernten Vertrauensschlüssels, anschließende erfolgreiche Installation und Prüfung. Testfixtures unter `rmmagent/agent/testdata/patch-transactions/`; Integrationstests verlangen explizit `QDT_PATCH_NATIVE_TEST=disposable-container` bzw. `QDT_PATCH_DNF_TEST=disposable-container`. Diese Fixtures verändern Paketquellen und Paketdatenbanken und gehören ausschließlich in Wegwerfcontainer.
- Windows-amd64-, Linux-amd64- und Linux-arm64-Testprogramme erfolgreich cross-kompiliert. **Kein echter WUA-Laufzeittest** und keine separate RHEL-/Fedora-Matrix durchgeführt.
- Gesamte Go-HTTP-API- und Datenbank-Upgrade-Tests bestanden. Die neue Migration und Freigaben wurden zusätzlich gegen einen eigenen PostgreSQL-16-Testcontainer geprüft: Gerätebindung, Prüfsumme, Lizenzbestätigung, Ablauf, einmalige Freigabe, ein aktiver Auftrag, unbestätigte Zustellung, Sequenzen, terminaler Status und genau ein Abschluss-Audit. Diese Integrationstests sind in der bestehenden Go-API-CI mit Race Detector verankert.
- 18 gezielte Frontendtests bestanden. Die vollständige Frontend-Suite hat **291 erfolgreiche und 3 fehlgeschlagene von 294 Tests**. Die drei Fehler liegen in den in dieser Arbeit unberührten Remote-Control-Tests `takeControl.test.mjs` (Input-Freigabe, fehlender `secureAttentionTimer`, fehlende `remoteStreamResolutions`).
- TypeScript, Produktionsbuild und Diff-Prüfungen bestanden; bestehende Warnung zu großen Bundles. Browserprüfung mit ausdrücklich simulierten Daten: Auswahl, vollständige Vorschau, gebundene Freigabe, Fortschrittsphasen, bestätigte Ergebnisse und Protokoll sowie Windows-Lizenzanzeige mit gesperrter Freigabe bis zur Bestätigung.

## Veröffentlichung

Vor dem Rollout Datenbanksicherung anlegen, Migration 053 anwenden und neue API, Oberfläche sowie Agenten koordiniert ausrollen. HTTP-/Proxy-Timeouts müssen die Vorschau (API-Kontext 190 Sekunden, Axios 200 Sekunden) und die Ergebnisprüfung (130/140 Sekunden) zulassen. Alte Agenten unterstützen die neuen RPCs nicht. Zuerst einen Windows-Testclient und repräsentative Linux-Testgeräte prüfen; keine breite automatische Verteilung aus diesem Arbeitsstand ableiten.
