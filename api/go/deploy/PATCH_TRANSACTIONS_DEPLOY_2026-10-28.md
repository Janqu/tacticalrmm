# Patch Management: Veröffentlichung am 28. Oktober 2026

Der Benutzer hat das Deployment ausdrücklich beauftragt und beide Windows-Dateien lokal am vorhandenen Hardwaretoken signiert. API, Oberfläche und Agenten-Release sind veröffentlicht. Es wurden Agenten aktualisiert, aber keine Betriebssystem-Patches freigegeben oder installiert.

## Produktiver Stand

- Agentenkanal: **2.11.1-qdt17**, [öffentlicher Manifest](https://rmm.q-dt.de/rmm-custom/agents/9f24dbafb6e6/2.11.1-qdt17/manifest.json).
- Beim abschließenden Abruf melden **136 Geräte** die neue Version mit frischem Check-in. Es bestehen **keine offenen qdt17-Agentenupdateaufträge**. Der einmalig gestartete reguläre Job hat 133 weitere Aufträge angenommen, bei null gemeldeten Fehlern und null unklaren Zustellungen. Offlinegeräte bleiben dem bestehenden regulären Updateverfahren überlassen.
- Patch-API: `rmm-go-patches.service`, nur Loopback `127.0.0.1:18087`; Binärdatei `/opt/rmm-go-trial/patch-api-qdt17`, SHA-256 `1da83feaf0b94b4bb6b5d110991a7d73da41b09d533fef8e4cc0d36d74f66b4c`.
- Migration **053_patch_transactions.sql** einschließlich Anwendungsrechten angewendet. Zwei produktive Vorschauen sind gespeichert; **kein Lauf ist freigegeben**.
- Aktive Oberfläche: `/var/www/rmm/releases/qdt-patches-20261028-1793224740207-entry`.
- Öffentlicher Patchbereich: `/patch-management/:agent_id`. Im vorhandenen Gerätemenü heißt der Einstieg **Transaktion vorbereiten**, im Windows-Updates-Tab **Transaktionsvorschau öffnen**. Bereits geöffnete RMM-Seiten einmal neu laden.

Die bestehende automatische Agentenverteilung und der Resolver-Timer sind wieder aktiv. Haupt-API, Installer-API, Callback-API, Patch-API und nginx sind aktiv; alle vier API-Prozesse haben den passenden qdt17-Kanal und dessen unveränderliche Artefakt-URL geladen.

## Begrenzung auf diesen Ausbau

Der vollständige lokale API-/Web-Arbeitsstand enthält weitere unveröffentlichte Änderungen, insbesondere zur Account-Sicherheit. Diese wurden nicht pauschal mit veröffentlicht. Die Patch-API verwendet die zum produktiven Schema passende bisherige Anmeldung und lässt über eine zusätzliche Anwendungssperre nur die Patchpfade passieren; nginx führt nur diese Pfade zum neuen Prozess. Migration 052 wurde nicht angewendet.

Die Oberfläche ist mit `api/go/deploy/patch-management/` als eigenständiger Einstieg gebaut. Der vorhandene manuelle Installationsaufrufer wurde eng geprüft und auf diesen Einstieg umgestellt. Seine Funktion versendet keinen alten Installationsauftrag mehr. Die Labels wurden angepasst; 173 Hauptmodule erhielten neue URL-Namen, damit zwischengespeicherte Module den neuen Einstieg nicht verdecken. Alle bisherigen Dateien sind weiterhin bytegleich vorhanden. Tickets, Dokumentation, Remote Background und die übrigen bestehenden Seiten bleiben auf ihrem vorherigen Stand.

Der Übergang wurde abschließend auch über die tatsächliche Geräteliste und die neue Schaltfläche im bisherigen Updates-Tab bestätigt. Der Rücklink führt zur Geräteübersicht, weil die alte Geräte-Einzelseite nach einer vollständigen Seitennavigation keine Auswahl aus dem Dashboard übernimmt. Die kleine Einstiegskorrektur hat eine eigene Sicherung unter `/var/backups/qdt-patch-entry-20261028/`; deren Rückrollskript prüft vor dem Zurücksetzen den Konfigurationshash. Alle übrigen Frontenddateien wurden dabei unverändert erhalten.

Der Agent basiert auf dem eingefrorenen qdt16-Quellstand mit gezielt ergänzten Patchinventur-/Transaktionsdateien, gemeinsamen Datenfeldern und RPC-Einstiegen. Verwendete API-/Agentenquellen samt finalen Dateihashes liegen außerhalb des öffentlichen Downloads unter `/var/tmp/qdt-patch-release-20261028/source-snapshot.tar.gz`, SHA-256 `b16f3e9dc9df9eaaf3853601a74bc1d4f16501c9a2f752cfc75a3523ad0e1ec7`. Lokal liegt derselbe Stand unter `/private/tmp/qdt-patch-release-20261028/`.

## Signaturen und Prüfung

Windows-amd64-Agent und Inno-Updatepaket haben gültige QDT-Authenticode-Signaturen, RFC3161-Zeitstempel und erfolgreiche Zertifikats-/Sperrprüfungen. Der kompatible Inno-Extractor beweist, dass der tatsächlich eingebettete Client bytegenau dem signierten Installationsclient entspricht. Die vorhandene lokale Innoextract-1.9-Version kann dieses Format nicht lesen; die Prüfung erfolgte mit dem bereits für qdt16 verwendeten kompatiblen Extractor in einem eigenen Container.

Die Release-Prüfung bestätigt das öffentliche Manifest und alle sechs vollständigen HTTPS-Downloads: Windows-Client und -Updater, Linux amd64/arm64, macOS amd64/arm64. Beide Mac-Dateien wurden mit der vorhandenen Developer ID signiert und strikt geprüft. Die Matrix entspricht qdt16; Windows 386 und FreeBSD wurden nicht ergänzt. Eine macOS-Notarisierung wurde wie beim bisherigen Release nicht durchgeführt.

Auf den bekannten Testgeräten **ADM1NPL4C3** (Windows 11) und **rmm** (Ubuntu 24.04) wurden zunächst nur die Agenten aktualisiert. Beide melden qdt17 und einen frischen Check-in. Der tatsächlich installierte Windows-Client hat SHA-256 `f188f0fd0820535600b874978da45497a4502d4c640439667e4144b3078d28b5`, sein Dienst ist `Running`. Der laufende Linux-Prozess entspricht dem veröffentlichten SHA-256 `f3702579e80d4cac1e5ceeda8775da663117598760c13d74adeaa91793ca4b6e`.

Die produktive Weboberfläche wurde mit der bereits bestehenden Browser-Anmeldung geprüft: Gerätebezeichnung, Verlauf, native WUA-/APT-Inventur und jeweils eine echte Transaktionsvorschau mit Prüfsumme, Ablaufzeit und Versionsbindung funktionieren. Die Vorschauen wurden nicht freigegeben. Windows meldete elf Einträge und zwei offene Updates, Linux 826 Pakete und vier offene Updates. Paketstände sind Momentaufnahmen.

Screenshots:

- `/Users/jqueisser/.codex/visualizations/2026/10/28/01a18394-e0f7-7f21-af92-1d079133511e/patch-management-production-windows.png`
- `/Users/jqueisser/.codex/visualizations/2026/10/28/01a18394-e0f7-7f21-af92-1d079133511e/patch-management-production-linux.png`

Gezielte Tests des eingefrorenen Agenten mit Race Detector, Patch-API-/Scope-Tests, isolierter Frontendbuild, zwei Tests der bestehenden Aufrufer-Umstellung und Syntaxprüfungen der Deploy-Werkzeuge bestanden. Die früher dokumentierten echten APT-/DNF-Installationstests fanden ausschließlich in Wegwerfcontainern statt. Eine echte Windows-Patchinstallation wurde auch bei dieser Veröffentlichung nicht gestartet.

## Sicherung und Rückfall

- Vollständiger Datenbankdump vor der Migration: `/var/backups/qdt-patches-20261028-1793224524212/database.dump`, rund 3,25 GB, `pg_dump` erfolgreich und Inhaltsverzeichnis mit `pg_restore --list` geprüft. Kein vollständiger Restoretest ausgeführt.
- API-/Frontend-Sicherung und Rückrollskript: `/var/backups/qdt-patches-20261028-1793224740207/rollback.sh`. Die additive Migration und Berichte werden bei einem Anwendungsrückfall erhalten.
- Agentenkanal-Sicherung und Rückrollskript: `/var/backups/qdt-agent-qdt17-canary-20261028/rollback-agent-channel.sh`. Das stellt den früheren Kanal wieder her und pausiert die automatische Verteilung. Bereits aktualisierte Geräte werden nicht automatisch heruntergestuft.
- Linux-Testgerät: vorherige Programmdatei und eigener Rückfall unter `/var/backups/qdt-agent-qdt17-canary-20261028/`.

Vor einem späteren Rückfall die inzwischen aktiven Konfigurationen vergleichen; vollständige alte nginx-/Kanaleinstellungen können spätere fremde Änderungen überschreiben. Die initiale Aktivierung wurde vor der öffentlichen Umschaltung wegen einer von `EnvironmentFile` übernommenen alten Portnummer angehalten. Die eigene, zuletzt geladene Datei `/etc/rmm-go-patches.env` behebt dies. Der bereits erfolgreich abgeschlossene Dump wurde beim zweiten Durchlauf wiederverwendet. Laufende Bestandsdienste wurden dabei nicht ersetzt.

Die beiden eigens gestarteten Paketierungs-/Prüfcontainer wurden nach erfolgreicher Veröffentlichung entfernt. Artefakte, Vorlagen, Quellen und Prüfdaten bleiben im privaten Staging erhalten. Es wurden keine Zugangsdaten in den Chat übernommen; die produktiven Funktionstests verwendeten die bestehende Browsersitzung und den bereits verbundenen RMM-Zugang.
