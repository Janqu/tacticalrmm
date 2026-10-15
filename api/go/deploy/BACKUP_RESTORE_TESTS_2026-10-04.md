# Backup- und Wiederherstellungstests — 04.10.2026

Ergebnis: lokale Prüfungen erfolgreich. Kein produktiver Restore durchgeführt.
SSH zum Server wurde mit `Permission denied (publickey)` abgewiesen.

| Prüfung | Ergebnis | Umgebung |
| --- | --- | --- |
| Agent: Backup/Restore, Verschlüsselung, Delta, Zweitkopie, Schlüsselimport, beschädigte Sicherungen | 25 Haupttests bestanden, Race Detector aktiv | `ignore/hardware-alerts-20261003/agent` |
| Go-API: Backup, Überwachung, Verifikation und Matrix-Zustellung | 28 Haupttests bestanden, Race Detector aktiv, PostgreSQL-Tests eingeschaltet | `ignore/backup-production-20261003/api`, lokale Testdatenbank |
| Backup-Oberfläche: Übersicht, Quellen, Verifikation, Proxmox, Restore | 16 Tests bestanden | `frontend` |
| Echter PostgreSQL-Dump und Restore | Bestanden | PostgreSQL 16.14 im lokalen Container `tacticalrmm-go-report-test` |

Keine Tests fehlgeschlagen oder übersprungen. Betriebssystemspezifische Windows-Tests
sind auf dem macOS-Testhost nicht Teil des ausgeführten Agent-Testpakets.

## Echter PostgreSQL-Test

Zwei neue, isolierte Datenbanken mit synthetischen Daten; vollständiger Custom-Dump
mit `pg_dump`, anschließend `pg_restore --exit-on-error --single-transaction`.
Verglichen wurden 1.000 Datensätze, Unicode, NULL, JSON, Binärdaten, eine View,
Constraints und der Sequenzzustand. Zusätzlich wurden der nächste Sequenzwert und
die wirksame Fremdschlüsselprüfung getestet. Ein auf 64 Bytes abgeschnittenes
Archiv wurde abgewiesen. Beide Testdatenbanken wurden anschließend entfernt;
die Entfernung wurde kontrolliert.

SHA-256 der verglichenen Daten:
`b2e5989a483bb3e1e3e3e669076c3d6b220175d469525658fc649b8147132a00`

Wiederholbar mit gestartetem lokalem Testcontainer:

```sh
rtk proxy sh docker/qdt-rmm/test_postgres_restore.sh
```

## Grenzen und noch offene Nachweise

Der PostgreSQL-Test prüft die nativen Datenbankwerkzeuge. Der verschlüsselte
Agent-Transport, Schlüsselimport und Restore aus der Zweitkopie werden separat
gegen lokalen HTTP-Teststorage geprüft. Damit ist kein durchgängiger Restore
aus dem produktiven Objektspeicher auf einen Ersatzrechner nachgewiesen.

Die nativen Agent-Tests für PostgreSQL, MariaDB/MySQL, MSSQL und ZFS verwenden
simulierte Exportwerkzeuge. Echte MariaDB-/MSSQL-Restores, ZFS-Receive sowie ein
bootfähiger Image-Restore bleiben offen. Es wurde keine produktive
Matrix-Nachricht versendet und keine neue Version ausgerollt.

Rohprotokolle: `ignore/backup-tests-20261004/` (`agent.jsonl`, `api.jsonl`,
`frontend.log`, `postgres-restore.log`). Die Agent- und API-Tests liefen jeweils
mit `-race -count=1`; PostgreSQL-Integrationen über
`TRMM_REPORT_TEST_POSTGRES=1 TRMM_MATRIX_DELIVERY_TEST_POSTGRES=1`.
