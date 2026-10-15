# Native Backups: Datenbanken, Windows-Images und ZFS

Go-API und Agent benötigen die neue Fähigkeit `backup_native`. Danach im Backup-Profil
**Vom Gerät laden** wählen, Quellen auswählen und Zeitplan speichern. Bestehende
Verschlüsselung, Aufbewahrung und Archiv-Wiederherstellung werden weiterverwendet.
Suche und Typfilter grenzen die Auswahl ein, ohne gewählte Quellen zu entfernen.
Nicht verfügbare konfigurierte Quellen bleiben mit Fehlerursache sichtbar; bereits
gewählte fehlerhafte Quellen können abgewählt werden. Fehlerhafte JSON-Konfiguration
erscheint als Hinweis. Dieselbe lokale Prüfung läuft vor jedem nativen Export.
Diese Prüfung testet Dateirechte, Pflichtfelder und Werkzeugverfügbarkeit, aber stellt
noch keine Datenbankverbindung her und garantiert keinen freien Staging-Speicher.
Native Exporte mit VSS-Modus `off` verwenden; die Werkzeuge erzeugen ihre eigenen
Sicherungen. Zu `vss_mode: required` für Dateiquellen und zur Einschränkung auf
Windows Server siehe [VSS-Schattenkopien](VSS_SHADOW_COPY.md). Dateiausschlüsse werden auf vollständige native Archive nicht angewendet.

## Quellen auf dem Agenten einrichten

Datei `<ProgramDir>/backup/native-sources.json`, Unix-Modus `0600`, unter Windows
ACL ausschließlich für SYSTEM, Administratoren und das Agent-Dienstkonto.
Auch Elternverzeichnisse, Zugangsdaten und Staging-Verzeichnisse vor fremden
Schreibzugriffen schützen. Keine Zugangsdaten in RMM-Pfade oder Profilnamen schreiben.
Die Konfiguration ist pro Gerät; sie wird nicht über die Oberfläche verteilt.

Beispiel für Linux (Pfade und Datenbanken anpassen):

```json
{
  "database://postgresql/erp": {
    "label": "Kundenverwaltung – PostgreSQL",
    "timeout_seconds": 3600,
    "service_file": "/etc/qdt-backup/pg_service.conf",
    "service": "erp"
  },
  "database://mariadb/erp": {
    "defaults_file": "/etc/qdt-backup/mariadb.cnf",
    "database": "erp"
  },
  "database://mysql/shop": {
    "defaults_file": "/etc/qdt-backup/mysql.cnf",
    "database": "shop"
  },
  "database://mssql/erp": {
    "server": "localhost",
    "database": "erp",
    "username": "backup_user",
    "password_file": "/etc/qdt-backup/mssql.password",
    "staging_dir": "/srv/qdt-sql-export"
  }
}
```

Optionales `label` benennt die Quelle in der Auswahl. Unbekannte Konfigurationsfelder
werden abgewiesen, damit Tippfehler nicht unbemerkt bleiben.

Datenbankexporte enden standardmäßig nach spätestens **3600 Sekunden** mit einem
Timeout-Fehler. `timeout_seconds` kann pro Datenbankquelle zwischen 1 und 86400 liegen;
0 oder ein fehlendes Feld verwendet den Standard. Der Agent beendet den Exportprozess,
wartet auf dessen Ende und entfernt unvollständige Archive. Für große Datenbanken das
Limit passend zum Wartungsfenster setzen. Das Limit gilt für den Export, nicht den
anschließenden Upload; Windows-Images behalten ihr beschriebenes Abbruchverhalten.

Benötigt `pg_dump`, `mariadb-dump`, `mysqldump` bzw. `sqlcmd` im PATH des
Agent-Dienstes. Optionales `tool` setzt einen absoluten Werkzeugpfad, z. B. unter
Windows. Zugangsdaten-Dateien müssen absolut, regulär und unter Unix `0600` sein.
PostgreSQL verwendet eine native Service-Datei mit `[erp]`, `host`, `dbname`, `user`
und Passwort oder einem geschützten `passfile`. MariaDB/MySQL verwendet eine native
Optionsdatei mit `[client]`, `host`, `user`, `password`. TLS entsprechend der Umgebung
in diesen Dateien konfigurieren; Zertifikatsprüfung wird nicht abgeschaltet.

PostgreSQL: Custom-Format einer Datenbank, **keine globalen Rollen und kein PITR**.
`pg_dump` muss zur Serverversion passen. Rollen separat dokumentieren/sichern.

MariaDB/MySQL: SQL-Dump mit Routinen, Events, Triggern und Binärdaten. Die globale
Lesesperre schützt auch nichttransaktionale Tabellen; **Schreibzugriffe warten während
des Exports**. Wartungsfenster und erforderliche Dump-/Lock-Rechte einplanen.

MSSQL: nur lokale Instanzen (`.`, `(local)`, `localhost`, optional `\INSTANZ`).
Ohne `username` wird integrierte Anmeldung verwendet. Der SQL-Dienst muss denselben
lokalen Staging-Pfad sehen und darin schreiben dürfen. Unter Linux einen dedizierten
gemeinsamen Gruppenordner mit Setgid (`2770`) verwenden: neue Exportordner erhalten
`0770`; Agent und SQL-Dienst benötigen diese Gruppe. Unter Windows vererbte ACLs
für beide Dienstkonten setzen. Backup verwendet `COPY_ONLY, CHECKSUM` und anschließend
`RESTORE VERIFYONLY ... WITH CHECKSUM`. Das ersetzt keinen echten Restore-Test.

## Windows-Systemimage

```json
{
  "image://windows/system": {
    "staging_dir": "\\\\backup-server\\qdt-staging\\pc01"
  }
}
```

`wbadmin`/Windows Server Backup und erhöhte Dienstrechte erforderlich. Das Dienstkonto
benötigt Zugriff auf die UNC-Freigabe, ohne interaktive Kennwortabfrage. Pro Lauf wird
ein eigenes Unterverzeichnis erstellt. `-allCritical -vssCopy` sichert die für den
Systemstart nötigen Volumes; zusätzliche Datenlaufwerke sind nicht automatisch enthalten.
Keine weitere wbadmin-Sicherung gleichzeitig starten. Ein RMM-Abbruch wartet auf das
Ende von wbadmin, damit ein weiterlaufender Windows-Backupdienst keine entfernten Dateien
beschreibt. Das UNC-Ziel benötigt Platz für ein vollständiges Image.

## ZFS

Installiertes `zfs` und Rechte für `list`, `snapshot`, `send` und `destroy` erforderlich.
Datasets und Zvols erscheinen automatisch unter **Vom Gerät laden**, z. B.
`zfs://tank/kunden`. Keine JSON-Konfiguration erforderlich.

Jede Quelle erhält einen temporären Snapshot mit eindeutigem Namen. `zfs send -w -p`
erstellt einen vollständigen Stream inklusive Eigenschaften; anschließend wird nur
dieser Snapshot entfernt. Untergeordnete Datasets einzeln auswählen. Kein rekursiver
Pool-Export, keine inkrementelle ZFS-Snapshot-Kette. Mehrere Datasets werden nacheinander
gesichert und haben deshalb keinen gemeinsamen atomaren Zeitpunkt.

ZFS-Verschlüsselung bleibt erhalten; Schlüssel müssen unabhängig gesichert werden.
Ein Snapshot allein garantiert keine Anwendungskonsistenz: Datenbanken zusätzlich nativ
sichern oder passende Vor-/Nach-Hooks zum Stilllegen verwenden. Temporär liegt ein
vollständiger Stream unter `<ProgramDir>/backup/native-staging`; dafür Platz vorhalten.

## Wiederherstellung und Betrieb

RMM **Dateien / Restore** stellt Archive unter `native/...` in einem neuen Verzeichnis
wieder her. Es überschreibt keine laufende Datenbank und empfängt keine Datasets automatisch.

- PostgreSQL: Custom-Dump mit `pg_restore` in eine vorbereitete Testdatenbank einspielen.
- MariaDB/MySQL: SQL-Dump enthält `CREATE DATABASE`/`USE`; zuerst auf isoliertem Testserver
  einspielen, nicht unkontrolliert auf eine produktive Instanz mit gleichem Datenbanknamen.
- MSSQL: `.bak` mit SQL Server wiederherstellen; Dateipfade bei Bedarf mit `WITH MOVE` ändern.
- Windows: komplette `WindowsImageBackup`-Struktur an der Wurzel eines passenden
  Wiederherstellungsmediums/einer Freigabe bereitstellen und über Windows RE wiederherstellen.
- ZFS: auf kompatiblem OpenZFS `zfs receive -u neuerpool/restore < backup.zfs` verwenden.
  Neues Ziel wählen, kein `-F`. Vor dem Mounten empfangene Eigenschaften prüfen.

Toolfehler, leere Archive oder Abbruch erzeugen keinen erfolgreichen Snapshot im RMM.
Kollidiert ein nativer Archivpfad mit einer Datei-Quelle, wird ebenfalls ohne
Erfolgsmanifest abgebrochen. Solche Quellen in getrennten Profilen sichern.
Ausgaben nativer Werkzeuge werden nicht in RMM-Logs übernommen, um Zugangsdaten nicht
offenzulegen. Das Agent-Verzeichnis `backup` wird von normalen Dateiquellen ausgeschlossen,
um Schlüssel, Konfiguration und laufende Exporte nicht erneut zu sichern. Schlüssel über
den bestehenden Schlüssel-Export separat aufbewahren.

Nach hartem Prozess-/Host-Abbruch können temporäre Dateien oder ein `qdt-export-*`-Snapshot
zurückbleiben. Erst laufende Jobs prüfen, dann ausschließlich den betroffenen Rest entfernen.
Regelmäßig echte Wiederherstellungen auf Testsystemen durchführen.

## Verifikationsstand

Automatisierte Tests verwenden kontrollierte Ersatzwerkzeuge für Exportbefehle,
Fehlerfälle und verschlüsselten Upload/Restore. Windows-Crossbuild prüft Kompilierung.
Reale Windows-/ZFS-Systemwiederherstellung und produktive SQL-Instanzen sind damit
noch nicht geprüft. Rollout benötigt neue API, Oberfläche und aktualisierte Agenten.

Referenzen: [OpenZFS send](https://openzfs.github.io/openzfs-docs/man/master/8/zfs-send.8.html),
[wbadmin](https://learn.microsoft.com/en-us/windows-server/administration/windows-commands/wbadmin-start-backup),
[pg_dump](https://www.postgresql.org/docs/current/app-pgdump.html),
[mariadb-dump](https://mariadb.com/docs/server/clients-and-utilities/backup-restore-and-import-clients/mariadb-dump),
[SQL Server COPY_ONLY](https://learn.microsoft.com/en-us/sql/relational-databases/backup-restore/copy-only-backups-sql-server).
