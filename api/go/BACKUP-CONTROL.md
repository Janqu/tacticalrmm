# Backup Control im RMM einrichten

Das RMM verwaltet die Verbindung zu `qdt-backup-control` pro Standort (Site).
Adresse, Mandant, Zugangstoken, private Zertifizierungsstelle und Aktivierung
werden im RMM eingestellt. Die Verbindung liegt in der RMM-Datenbank; das Token
wird mit Fernet verschlüsselt. Der Browser erhält gespeicherte Tokens nicht zurück.

```mermaid
flowchart LR
  UI[RMM: Backup Control] --> RMM[RMM-Backend]
  RMM -->|HTTPS: Profile, Zeitpläne, Status| Control[Backup Control]
  Agent[Backup-Agent] -->|Claim, Lease, Status| RMM
  Agent -->|verschlüsselte Backup-Daten| LB[Loadbalancer]
  LB --> Data1[Backup-Server 1]
  LB --> Data2[Backup-Server 2]
  Data1 --> S3[Gemeinsamer S3-Speicher]
  Data2 --> S3
```

Das RMM transportiert Verwaltungsanfragen und vermittelt authentifizierte
Agent-Callbacks. Der Agent schreibt verschlüsselte Blöcke und das Manifest je nach Profil lokal,
auf eine eingebundene NAS-Freigabe oder direkt zum Datenserver/Loadbalancer.
Im kombinierten Modus erstellt er zuerst die lokale Sicherung und lädt sie danach hoch. Der Controller-Operator-Schlüssel bleibt im
RMM; der Agent erhält kurzlebige Repository-/Run-Tokens. Nach expliziter Verbindung
pollt der Agent alle 30 Sekunden nach Aufträgen, auch für Controller-Zeitpläne.
Der bisherige RMM-Backup-Bereich und seine Profile bleiben bestehen.

## Installation und einmalige Servervorbereitung

1. Zuerst die passende neue Version von **Backup Control** bereitstellen. Sie muss
   `GET /v1/identity`, `GET /v1/profiles/{id}` sowie die neuen
   `/v1/operator/agents/{agent_id}/...`-Delegationsrouten unterstützen. Die Identitätsabfrage
   wird beim Verbindungstest verwendet; eine ältere Version reicht nicht aus.
2. Auf Backup Control einen eigenen Mandanten pro RMM-Standort sowie ein Token
   mit Rolle `operator` in der geschützten Client-Datei konfigurieren. Die Datei
   wird beim Prozessstart gelesen; Änderungen benötigen einen Neustart. Für die RMM-Bridge benötigen Agenten keine separaten
   Controller-Tokens. Ihre Identität wird aus dem vorhandenen RMM-Agent-Token
   ermittelt; der Controller erhält die exakt gebundene Agent-ID.
3. RMM-Datenbank sichern und Migration
   `migrations/094_backup_control.sql` einmal auf der bestehenden RMM-Datenbank
   ausführen. Sie benötigt die vorhandene Tabelle `clients_site` und legt die
   Verbindungstabelle an. Das Projekt enthält dafür SQL-Dateien, keinen eigenen
   Migrations-CLI-Befehl. Beispiel mit einer zuvor eingerichteten PostgreSQL-
   Service-Verbindung namens `qdt-rmm`:

   ```sh
   psql 'service=qdt-rmm' -v ON_ERROR_STOP=1 --single-transaction \
     -f migrations/094_backup_control.sql
   ```

   Den Service-Namen durch die eigene Verbindungsdefinition ersetzen. Zugangsdaten
   gehören in die geschützte PostgreSQL-Konfiguration, nicht in diese Anleitung.
   Die Migration kopiert oder löscht keine bestehenden Backup-Profile.
4. Einen dauerhaften Verschlüsselungsschlüssel für das **RMM-Backend** bereitstellen.
   `QDT_BACKUP_CONTROL_KEY_FILE` verweist auf eine Datei mit einem Fernet-Schlüssel:
   32 zufällige Bytes, URL-sicher Base64-kodiert. Ist die Variable leer, wird die
   vorhandene Datei aus `QDT_INVENTORY_ATTACHMENT_KEY_FILE` verwendet. Ohne einen
   gültigen Schlüssel können gespeicherte Zugangsdaten nicht verwendet werden.
   Beispiel zum Erzeugen einer **neuen**, noch nicht vorhandenen Schlüsseldatei:

   ```sh
   python3 - <<'PY'
   import base64
   import os
   path = '/etc/qdt-rmm/backup-control.key'
   fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
   with os.fdopen(fd, 'wb') as output:
       output.write(base64.urlsafe_b64encode(os.urandom(32)) + b'\n')
   PY
   ```

   Verzeichnis vorher anlegen und Dateieigentümer so setzen, dass ausschließlich
   der RMM-Dienst und die Administration lesen können. Die Datei getrennt und
   geschützt sichern. Sie wird **nicht** im Webdialog eingegeben. Vorhandene
   Schlüssel nicht einfach ersetzen: Bereits verschlüsselte Tokens wären danach
   unlesbar. Beim Fallback betrifft ein Wechsel auch Inventar-Anhänge.
5. Aktualisiertes RMM-Backend und Frontend ausrollen. Dem Backend die Schlüsseldatei
   in seiner Dienstkonfiguration zuweisen und den Prozess neu starten. Control-URL
   und Operator-Token werden anschließend im RMM gepflegt und benötigen keine
   RMM-Umgebungsvariablen.

Der RMM-Schlüssel ist weder der Ed25519-Signaturschlüssel von Backup Control noch
das Kennwort für die Verschlüsselung einer Sicherung. Diese Schlüssel haben
unterschiedliche Aufgaben und bleiben getrennt. S3-Zugangsdaten, TLS-Zertifikate,
Loadbalancer und Dienstinstallation bleiben Aufgaben der Backup-Server-Einrichtung.

## Verbindung im RMM

Im Menü **Backup Control** den RMM-Standort wählen und dessen Verbindung bearbeiten:

| Einstellung | Bedeutung |
| --- | --- |
| Name | Verständliche Bezeichnung der Verbindung |
| HTTPS-Adresse | HTTPS-Origin von Backup Control, optional mit Port; ohne Pfad, Parameter oder Zugangsdaten |
| Mandant | Exakter `tenant` des Operator-Tokens auf Backup Control |
| Aktiviert | Verbindung für Verwaltungsaktionen freigeben |
| Token | Operator-Token beim ersten Speichern oder bei einem Austausch eingeben |
| CA-Zertifikat | Optionales PEM-Zertifikat einer privaten Zertifizierungsstelle; leeres Feld entfernt die zusätzliche CA |

Bei einem Datenserver-Pool zeigt `QDT_CONTROL_DATA_URL` auf dessen gemeinsame
HTTPS-Adresse. Das ist eine andere Verbindung als die im RMM eingetragene
Control-Adresse. Ein Caddy-, HAProxy- oder Hetzner-Loadbalancer vor den Datenservern
verteilt nicht automatisch die SQLite-basierte Control-Instanz.

Nach dem Speichern den Verbindungstest ausführen. Er prüft über `/v1/identity`,
dass Token und Ziel tatsächlich zum eingestellten Mandanten gehören und die Rolle
`operator` besitzen. Ein erfolgreicher Test bestätigt weder S3-Zugriff noch einen
vollständigen Backup- oder Restore-Ablauf. Nach Änderungen erneut testen.

Der Browser dient nur zur einmaligen Eingabe beziehungsweise Ersetzung des Tokens.
Gespeicherte Tokens werden nicht über GET zurückgegeben und nicht im Browser
persistiert. Eine leere Token-Eingabe beim Bearbeiten behält das vorhandene Token,
solange HTTPS-Origin und Mandant unverändert bleiben. Bei einem anderen Ziel oder
Mandanten ist ein neues Token erforderlich. Die verschlüsselten Zugangsdaten sind
an Standort, Origin und Mandant gebunden.
Die Versionsnummer verhindert das unbemerkte Überschreiben paralleler Änderungen:
Bei einem Konflikt die Verbindung neu laden und die gewünschte Änderung erneut
anwenden.

## Standort- und Mandantengrenzen

Zusätzlich zur Sichtbarkeit des Standorts gelten die RMM-Rollenrechte:

| Aktion | Erforderliches RMM-Recht |
| --- | --- |
| Verbindungen auflisten, Profile, Zeitpläne, Aufträge und Nodes lesen | `can_list_sites`, `can_manage_sites` oder `can_edit_core_settings` |
| Verbindung bearbeiten oder testen, vollständige Verbindungsdaten lesen | `can_edit_core_settings` |
| Profile und Zeitpläne ändern, Auftrag starten/abbrechen, prüfen oder wiederherstellen | `can_manage_sites` |

Eine Control-Operator-Berechtigung ersetzt diese RMM-Prüfung nicht. Vor jeder
weitergeleiteten Verwaltungsoperation prüft das Backend außerdem erneut die
Control-Identität. Nur die zum konfigurierten Mandanten passende Operator-Rolle
wird akzeptiert.

Eine Verbindung gehört genau zu einem RMM-Standort. Dieselbe Kombination aus
Control-Basisadresse und Mandant kann nicht zwei Standorten zugeordnet werden.
Für weitere Standorte auf derselben Control-Instanz separate Mandanten und
Operator-Tokens anlegen. Das verhindert, dass ein gemeinsam genutztes Token die
Zuordnung der Backup-Verwaltung zwischen Standorten aufweicht.

Profile und Aufträge werden auf Agent-IDs des gewählten RMM-Standorts begrenzt.
Eine lediglich ähnlich geschriebene ID oder ein gleicher Hostname reicht nicht.
Im Profil **Agent verbinden** aktiviert den Worker des aktualisierten Agenten.
Die Bridge verwendet dessen vorhandene RMM-Authentifizierung; sie verteilt keine
dauerhaften Controller-Zugangsdaten an Endgeräte. Nach einem Standortwechsel die Zuordnung prüfen, bevor neue Aufträge
angelegt werden.

## Profile, Zeitpläne und Aufträge

Die Einrichtung erfolgt im Dialog:

1. Standortverbindung speichern und testen.
2. Profil mit Agent, Quellen und Speichermodus erstellen:
   - `online` (Standard): direkt zum Datenserver/Loadbalancer; kein lokaler Zielpfad.
   - `local`: ausschließlich auf lokalen Datenträger oder NAS sichern.
   - `local_then_online`: zuerst lokal/NAS sichern, anschließend diese Kopie hochladen.
   Für lokale Modi `destination_path` als absoluten Pfad auf dem Agenten angeben,
   etwa `/mnt/backup`, `D:\Backup` oder `\\nas\backup`. Der Agent-Dienst benötigt
   Zugriff auf die Freigabe. SMB-/NFS-Mounts und Anmeldedaten werden außerhalb dieses
   Dialogs eingerichtet. `data_url` ist die HTTPS-Origin des Loadbalancers oder
   einzelnen Datenservers; leer verwendet den Controller-Standard. Im lokalen Modus
   bleibt sie leer. Speichermodus und Zielpfade sind nach Erstellung unveränderlich;
   ein Zielwechsel benötigt ein neues Profil oder eine gesonderte Migration.
3. **Agent verbinden** aktivieren. Der installierte Agent muss diese Version unterstützen.
4. Bei Image-Sicherungen die Quelle über **Image-Quelle einrichten** speichern und
   zum Profil hinzufügen. Vorhandene Quellen lassen sich vom Agenten laden.
5. **Schlüssel einrichten** mit einem mindestens zwölf Zeichen langen Kennwort
   ausführen. Ein bestehendes Recovery-Paket wird entschlüsselt und geprüft;
   ein neues wird nur bei bestätigtem Nichtvorhandensein erstellt. Kennwort sicher
   aufbewahren. Das verschlüsselte Recovery-Paket liegt lokal unter
   `<destination_path>/qdt-backup/<repo_id>/keys/recovery.json` beziehungsweise im
   Online-Repository. Der kombinierte Modus benötigt bei der Einrichtung beide
   Ziele und prüft, dass dieselben Schlüssel verwendet werden. Lokale Profile
   benötigen keinen Datenserver-Token. Der Agent speichert den Repository-Schlüssel lokal geschützt;
   wiederkehrende Aufträge benötigen keine erneute Kennworteingabe.
6. Einen manuellen Auftrag prüfen und anschließend den Intervall-Zeitplan aktivieren.

`vss_mode` ist `off` oder `required` für Dateisicherungen. Native Image-/ZFS-Quellen
verwenden eigene Snapshots und benötigen `off`. `upload_concurrency` erlaubt 1–8
Uploads (0: Standard 4); `chunk_bytes` erlaubt 64 KiB bis 8 MiB (0: Standard 8 MiB).
Mehr parallele Uploads erhöhen den Speicherbedarf. Der lokale Modus meldet
`local_complete`, der Online-Modus beziehungsweise der vollständig hochgeladene
kombinierte Modus meldet `uploaded`. Beide Zustände bleiben ungeprüft: Sie ersetzen
keinen Restore-Test. Ein fehlgeschlagener Upload im kombinierten Modus darf nicht
als erfolgreicher Online-Abschluss erscheinen; die fertige lokale Kopie bleibt
zur Fehleranalyse und Wiederherstellung erhalten. `bytes_uploaded` zählt die
Online-Übertragung und bleibt bei rein lokalen Aufträgen null. Es gibt keine
automatische Bereinigung lokaler Sicherungen und keine automatische Freigabe-
Einbindung; das Zielverzeichnis muss vorhanden und für den Agent-Dienst schreibbar sein.

Alte Profile mit nichtleerem `destination_path`, aber ohne expliziten Speichermodus,
werden nicht stillschweigend auf eine neue Bedeutung umgestellt. Für diese Profile
ein neues Profil mit dem gewünschten Modus erstellen. Alte Profile ohne lokalen
Zielpfad bleiben als `online` verwendbar.

### Image-Quellen

| Quelle | Einrichtung im RMM | Ergebnis / Grenze |
| --- | --- | --- |
| `image://windows/system` | Explizite Volumes, z. B. `C:`; 1–4 parallele Volumes; Timeout | Rohe Volumes aus VSS-Snapshots direkt streamen, keine UNC-Image-Zwischenablage |
| `image://lvm/data` | Volume-Gruppe, Logical Volume, Snapshot-Reserve in MiB, Timeout | Snapshot-basiertes Block-Image; Linux und vorhandene LVM-Werkzeuge erforderlich |
| `zfs://pool/dataset` | Dataset | Vorhandenen nativen ZFS-Snapshot-/Send-Pfad verwenden |

Windows-Snapshots sind derzeit pro Volume crash-konsistent, ohne koordinierten
VSS-Writer-/Mehrvolume-Snapshot. EFI, Partitionstabelle und automatische Bare-Metal-
Wiederherstellung sind nicht enthalten. VSS und LVM benötigen weiterhin lokale
Snapshot-/Copy-on-Write-Kapazität. Ext4 benötigt für diesen Live-Image-Pfad ein
LVM-Volume; ein beliebiges aktiv beschriebenes Blockgerät wird nicht roh gesichert.
Die RMM-Konfiguration erlaubt keine eigenen Programme, Zugangsdaten oder Freigabe
zerstörender Restore-Funktionen. Bestehende lokale Quellen mit solchen Einstellungen
werden nicht überschrieben; dafür einen neuen Alias wählen.

Datenserver-TLS wird anhand des Betriebssystem-Vertrauensspeichers des Agenten
geprüft. Die CA im RMM-Verbindungsdialog gilt ausschließlich für RMM→Controller.
Private Datenserver-CAs müssen daher auch auf den Agenten vertrauenswürdig sein.
Alle Server hinter einem Loadbalancer müssen denselben S3-Bucket/Namespace und
JWT-Prüfschlüssel verwenden. Der Controller bleibt eine einzelne SQLite-Instanz.

Ein manueller Start legt einen Auftrag in der Control-Warteschlange an. Erst ein
angebundenes Endgerät übernimmt ihn mit einer Lease. Ein Abbruch kann bei einem
laufenden Auftrag zunächst nur angefordert sein; der Agent muss ihn bestätigen.
`uploaded` bedeutet, dass der Agent einen Upload gemeldet hat. Es bedeutet nicht,
dass Wiederherstellbarkeit oder Anwendungs-Konsistenz geprüft wurden.

Die vorhandenen Legacy-Profile werden nicht automatisch migriert. Vor einem
späteren Umstieg doppelte Zeitpläne vermeiden und einen vollständigen Restore-Test
durchführen. Der neue Dialog ersetzt die bisherigen Backup-Funktionen nicht.

### Datenbanken (Applikations-Backup)

Benötigt Migration `100_backup_control_database.sql` und einen Agenten mit der
Fähigkeit `database_sources`. Der Controller bleibt unverändert.

- Einrichten, Testen und Entfernen: `can_manage_sites` und `can_restore_backups`.
  Das Kennwort läuft einmal über den verifizierten TLS-Kanal zum Gerät und liegt nur
  dort in `backup/databases.json` (0600, unter Windows zusätzlich DPAPI). RMM,
  Controller, Audit und Protokolle enthalten es nicht.
- Wiederherstellen: `can_restore_backups`. Der Auftrag liegt in
  `qdt_backup_database_restore`; der Controller sieht nur einen Markierungspfad. Der
  Agent erhält die Angaben ausschließlich vom RMM, gebunden an einen Lauf.
  Beim Abholen muss der Agent `database_sources` melden; sonst lehnt das RMM den Lauf ab.
  Antwortet das Gerät nicht, bleibt der Lauf offen und der Agent holt ihn erneut ab.
- Schutzpläne für Datenbanken (Anlegen, Ändern, Anwenden): zusätzlich `can_restore_backups`.
- Audit: Wiederherstellungen nennen Quell-Lauf, Datenbanksystem, Ziel, Datenbank und Art;
  Datenbanknamen im Laufprotokoll sieht nur, wer `can_restore_backups` hat.
- Standard ist eine Kopie unter neuem Namen. Überschreiben verlangt den eingegebenen
  Datenbanknamen und `"allow_restore": true` der Instanz in `databases.json`; nur ein
  lokaler Administrator kann das setzen. `false` verbietet jede Wiederherstellung.
- Protokollsicherungen (SQL Server) laufen mit jedem Lauf des Plans, Vollsicherungen
  im eingestellten Abstand. Ein anderes Programm darf die Protokolle nicht sichern.
- `native-sources.json` gilt weiter für Quellen, die nicht in `databases.json` stehen.

### Active Directory

`GET agents/<id>/ad/` liest den Zustand eines Domänencontrollers (Leserecht).
`POST agents/<id>/runs/<punkt>/ad/<aktion>/` sowie `agents/<id>/ad/guide|close/`
brauchen `can_restore_backups` und werden mit Benutzer, Gerät und Punkt, aber ohne
Objekt- oder Attributwerte protokolliert. Öffnen, Lesen, Ändern und Anleitungen verlangen
den Domänennamen; der Agent prüft ihn. Eine Sitzung gehört dem Benutzer, der sie geöffnet
hat; fremde Sitzungen beendet nur, wer `can_edit_core_settings` hat.
Ohne `active_directory_objects` des Agenten lehnt das RMM alles außer Zustand, Anleitung
und Schließen ab (`ad_objects_locked`), bevor es ein Lese-Token anfordert; der Zustand
enthält dafür `objects_released`.
Verzeichnisdaten werden durchgereicht und nicht gespeichert. Ein vorgeschalteter
Proxy muss 110 Sekunden auf die Antwort warten. Die Quelle
`image://windows/systemstate` wird abgelehnt, bis ein Agent `windows_system_state`
meldet. Ablauf, Grenzen und Testskript: `docs/backup-active-directory.md` im Agenten.

## Sicherung prüfen und Dateien wiederherstellen

Auf abgeschlossenen Sicherungsaufträgen erscheinen **Prüfen** und
**Wiederherstellen**. Bei fehlgeschlagenen oder abgebrochenen Aufträgen erscheinen
die Aktionen zusätzlich, wenn der Controller zuvor den vollständigen lokalen
Manifest-Commit bestätigt hat. Diese Aufträge bleiben fehlgeschlagen beziehungsweise
abgebrochen; die lokale Kopie wird getrennt angezeigt und ist noch nicht geprüft. Prüf- oder Restore-Aufträge selbst können nicht erneut als
Sicherungsquelle verwendet werden. Quelle und Ziel-Agent müssen aktuell demselben
sichtbaren RMM-Standort zugeordnet sein.

1. Abgeschlossene Sicherung auswählen: `uploaded` für Online-Daten beziehungsweise
   `local_complete` für die lokale Sicherung. Bei vollständig hochgeladenen
   kombinierten Sicherungen kann die Online- oder lokale Kopie verwendet werden.
   Fehlgeschlagene/abgebrochene Aufträge mit bestätigtem lokalem Commit bieten nur
   die lokale Kopie an, niemals den möglicherweise unvollständigen Online-Speicher.
2. Online kann auf einem anderen Agenten desselben Standorts geprüft oder
   wiederhergestellt werden. Lokale Kopien werden ausschließlich vom ursprünglichen
   Agenten aus dem gespeicherten Zielpfad gelesen. Den Ziel-Agenten verbinden und
   auf eine Version mit `control_recovery_jobs` aktualisieren. Vor Einplanung prüft
   das RMM diese Fähigkeit am erreichbaren Agenten. Ältere Agenten können keine
   Prüf-/Restore-Aufträge übernehmen; der Claim muss `recovery_jobs: true` melden.
   Bei lokalen Aufträgen mit hinterlegtem Manifest-Hash muss der Agent zusätzlich
   `control_local_copy_recovery` unterstützen und beim Claim
   `local_copy_recovery: true` melden. Der Auftrag bindet den zuvor gespeicherten
   Manifest-Hash; ein abweichendes Manifest wird nicht als diese Sicherung gelesen.
3. Fehlt der Repository-Schlüssel auf dem Ziel-Agenten, **Vorhandenen Schlüssel auf
   Ziel-Agent wiederherstellen** mit dem Recovery-Kennwort ausführen. Diese Aktion
   verwendet ausschließlich `recover`; sie erzeugt keinen neuen Schlüssel. Für
   Online-Pakete erhält der Agent ein kurzlebiges Token mit Leseberechtigung.
4. **Prüfen** liest die vollständige Sicherung und prüft die kryptografische
   Integrität. Für **Wiederherstellen** einen absoluten übergeordneten Zielordner auf
   dem Agenten angeben, etwa `/srv/restore` oder `D:\Restore`. Optional exakte
   Dateipfade aus der Sicherung auswählen; leer bedeutet alle Dateien.
5. Auftrag einplanen und dessen Ergebnis beobachten. Wiederherstellungen landen in
   einem neuen Unterordner; dessen Pfad, Dateianzahl und Byteanzahl erscheinen im
   Auftrag. Bestehende Systemplatten werden nicht überschrieben. Ein Abbruch kann
   einen unvollständigen Ausgabeordner hinterlassen.

`verified` bestätigt die Dateiintegritätsprüfung; `restored` bestätigt die
Dateiwiederherstellung. Keiner dieser Status bestätigt Bootfähigkeit,
Anwendungskonsistenz oder eine vollständige Bare-Metal-Wiederherstellung. Auch
Image-Inhalte werden hier als Dateien ausgegeben; ein Schreiben auf physische
Datenträger gehört nicht zu dieser Funktion. Nach einem Agent-Absturz wird eine
Wiederherstellung nicht automatisch erneut ausgeführt; Ergebnis und mögliche
Teilausgaben müssen geprüft werden.

## RMM-API

Die Endpunkte verwenden die normale RMM-Authentifizierung und dieselben
Standort- und Rollenprüfungen wie der Dialog. Das Operator-Token wird vom Backend
geladen; es gehört nicht in nachfolgende Verwaltungsanfragen aus dem Browser.

`GET /qdt_backup/control/connections/` liefert die sichtbaren Verbindungen ohne
Token und ohne CA-Inhalt; `token_set` und `ca_set` zeigen deren Vorhandensein an.
Die folgenden Pfade beziehen sich auf
`/qdt_backup/control/sites/{site_id}/`:

| Methode | Relativer Pfad | Funktion |
| --- | --- | --- |
| GET | `connection/` | Verbindungsmetadaten lesen; CA-Inhalt nur mit `can_edit_core_settings`, niemals Token |
| PUT | `connection/` | Verbindung mit `name`, `base_url`, `tenant`, `enabled`, `token`, `ca_pem`, `version` speichern |
| POST | `connection/test/` | Gespeicherte Verbindung auf Mandant und Operator-Rolle prüfen |
| GET / POST | `profiles/` | Profile lesen oder anlegen |
| PUT | `profiles/{profile_id}/` | Profil aktualisieren |
| GET / PUT | `profiles/{profile_id}/schedule/` | Zeitplan lesen oder ersetzen |
| POST | `profiles/{profile_id}/runs/` | Auftrag vormerken |
| GET | `runs/` | Aufträge lesen |
| POST | `runs/{run_id}/cancel/` | Abbruch anfordern |
| GET | `nodes/` | Gemeldete Backup-Nodes lesen |
| POST | `agents/{agent_id}/configure/` | Agent-Worker mit festem RMM-Callback verbinden |
| POST | `agents/{agent_id}/image-config/` | Eingeschränkte native Capture-Einstellungen speichern |
| POST | `profiles/{profile_id}/key/` | `setup`, `publish` oder `recover` mit Kennwort |
| POST | `runs/{run_id}/recovery/` | Prüf-/Restore-Auftrag mit `kind`, `agent_id`, `source_location`, `restore_path`, `paths` und `Idempotency-Key` |
| POST | `runs/{run_id}/recovery-key/` | Vorhandenen Schlüssel für `agent_id`, `source_location` mit `password` wiederherstellen |

### Schutzpläne für mehrere Geräte

`migrations/096_backup_control_plan.sql` legt Pläne und Mitglieder an. Profile,
Zeitpläne und Sicherungen bleiben im Controller des jeweiligen Standorts. Pfade
unter `/qdt_backup/control/plans/`:

| Methode | Relativer Pfad | Funktion |
| --- | --- | --- |
| GET / POST | (leer) | Sichtbare Pläne lesen oder Plan mit `name`, `settings` anlegen |
| GET / PUT / DELETE | `{plan_id}/` | Lesen, mit `version` ändern, Zuordnung aufheben |
| PUT / DELETE | `{plan_id}/members/{agent_id}/` | Gerät aufnehmen oder herausnehmen |
| POST | `{plan_id}/members/{agent_id}/apply/` | Plan auf ein Gerät anwenden, beliebig wiederholbar |

Mitglieder fremder Standorte bleiben unsichtbar (`limited: true`). Solange es sie
gibt, sind Ändern und Löschen des Plans gesperrt. Löschen und Herausnehmen lassen
Profile und laufende Zeitpläne unverändert.

`apply/` liefert `last_state`: `done`, `key_required`, `offline`, `not_connected`,
`agent_outdated`, `unsupported`, `busy`, `moved` oder `error`. Ohne Schlüssel bleibt
der Zeitplan aus: erst `profiles/{profile_id}/key/`, dann `apply/` wiederholen. Als
Nachweis gelten ein erfolgreicher Schlüsselaufruf oder eine abgeschlossene Sicherung.
Der Profilname endet mit `[Plan xxxxxxxx]`; daran wird ein Profil nach einer verlorenen
Antwort wiedererkannt. Die Endung im Controller nicht entfernen.

Agent-Callbacks liegen unter `/qdt_backup/control/agent/`: `claim/` und
`runs/{run_id}/renew/`, `finish/`, `data-token/`, `local-commit/`.
`local-commit/` übermittelt `lease_token` und `manifest_sha256` (64 kleingeschriebene
Hexadezimalzeichen). Der Controller speichert den Hash erst nach gültiger Lease-
und Eigentumsprüfung. `local_manifest_sha256` ist ein Commit-Nachweis, kein
Prüfstatus. Lokale Wiederherstellungsaufträge übernehmen ihn als
`task.source_manifest_sha256`. Sie akzeptieren nur die normale
Agent-Token-Authentifizierung und leiten Agent und Standort aus der RMM-Datenbank
ab. Browser können keine fremde Agent-ID im Callback vorgeben.

Auftragseinplanung benötigt `Idempotency-Key` (1–128 ASCII-Zeichen); bei
verlorener Antwort dieselbe Kennung wiederverwenden.

Beim erstmaligen Speichern ist die Version `0`; nach Änderungen den jeweils
zurückgegebenen aktuellen Versionswert verwenden. Das ist keine API zur Installation
von Betriebssystemdiensten oder zur Änderung von S3-Zugangsdaten auf Datenservern.
Control-Listen sind aktuell auf die neuesten 100 Einträge begrenzt; die
RMM-Standortfilterung erweitert dieses Limit nicht.

## MCP-Werkzeuge

Die Backup-Werkzeuge des MCP-Servers sprechen dieselben RMM-Routen unter
`/qdt_backup/control/` an wie die Oberfläche; Rollen und Standortgrenzen des API-Schlüssels
gelten unverändert. Neu sind `list_backup_plans`, `save_backup_plan`,
`add_backup_plan_member` (ersetzt das Zuweisen eines Profils und wendet den Plan sofort an),
`apply_backup_plan`, `remove_backup_plan_member` und `get_backup_key_status`. Lauf-Werkzeuge
(`start_backup`, `cancel_backup`, `restore_backup`, `verify_backup`, `browse_backup_files`,
`copy_backup_key`, `list_backup_destinations`, `check_backup_recovery`) arbeiten mit `site_id`
auf dem Controller; Profil-IDs sind Zeichenketten (UUID des Controllers oder Nummer eines
Altprofils). Schreibende Aufrufe erhalten je Aufruf einen eigenen `Idempotency-Key`.

Während des Umzugs liefern `list_backup_profiles`, `list_backup_runs` und
`get_backup_overview` beide Quellen mit `source: control` bzw. `source: legacy`. Altprofile
sind nur lesbar: Anlegen, Starten und Ändern lehnt der MCP-Server ab; erlaubt bleiben
Pausieren (`update_backup_profile` mit `enabled=false`) und Archivieren, damit ein Gerät
nach dem Planbeitritt nicht doppelt gesichert wird. Wiederherstellen aus alten Läufen
bleibt möglich. Schlüsselpakete werden über MCP nicht ausgeliefert.

## Was das RMM dem Controller nicht glaubt

- **Wiederherstellung und Prüfung:** Das RMM vermerkt jeden Auftrag als Prüfsumme über
  Lauf, Quelle, Pfade, Ziel und Geräte, bevor es den Controller fragt. Ein Gerät erhält
  nur Aufträge, die dazu passen, und nur unter einer Lease. Automatische Prüfungen des
  Controllers auf dem Quellgerät bleiben erlaubt; sie schreiben nichts. Aufträge aus der
  Zeit vor Migration 099 werden abgelehnt und müssen neu gestartet werden. Der
  Notfallweg mit eigenem Gerätetoken läuft nicht über das RMM.
- **Sicherungen:** Quellen, Aus- und Einschlüsse, Speicherart und lokales Ziel müssen dem
  entsprechen, was das RMM zuletzt für das Profil gespeichert hat. Profile von vor
  Migration 099 sind bis zum nächsten Speichern, Planlauf oder Einrichten eines Skripts
  unbekannt und werden bis dahin nicht verglichen. Wer Profile direkt am Controller
  ändert, speichert sie danach im RMM neu. Ein abgelehnter Lauf endet mit Begründung.
- **Skripte** gehören zu Verbindung, Mandant, Profil und Gerät, werden je Lauf einmal und
  je Profil höchstens einmal in der Minute ausgegeben. Auf Geräten mit Skripten läuft
  kein Profil, das das RMM nicht kennt. Starts, Zeitplan, Profil und Planlauf benötigen
  dann zusätzlich `can_run_scripts`. Der Inhalt eines Skripts wird nicht festgeschrieben:
  Es läuft die Fassung, die beim Lauf in der Skriptverwaltung steht. Wer dort Skripte
  bearbeiten darf, bestimmt also, was auf dem Gerät läuft; das Protokoll nennt ID,
  Optionen und Prüfsumme der Argumente. Nach einem Skript bleibt kein von ihm
  gestarteter Prozess übrig; Hintergrunddienste über den Dienstmanager starten.
  Ausgaben stehen nur maskiert im Agentenlog des Geräts.
- **Datenserver:** Neue Adressen trägt nur `can_edit_core_settings` ein. Die Überwachung
  verbindet sich mit privaten Adressen nur, wenn sie beim Anlegen eines Profils so
  freigegeben wurden oder auf dem Host des Controllers liegen.
- **Benachrichtigungen** enden mit den Rechten dessen, der die Regel zuletzt gespeichert
  hat, und wenn ein Standort den Kunden wechselt; die Regel ist dann als `blocked`
  gekennzeichnet und wird durch erneutes Speichern fortgesetzt. Vor dem Deaktivieren
  eines Kontos dessen Regeln übernehmen.

## Abbruch und Wiederanlauf

Der Agent erneuert seine Lease alle 30 Sekunden. Bei fehlgeschlagener Erneuerung
stoppt er Capture und Upload, statt ohne gültige Zuständigkeit weiterzuarbeiten.
Ein lokales Journal wird vor Claim/Capture geschrieben. Nach Prozessabbruch wird
ein bereits begonnener Capture nicht automatisch neu gestartet oder als erfolgreich
markiert. Ohne gültigen Upload-Checkpoint wird ein noch gültiger Lauf als
fehlgeschlagen abgeschlossen; eine abgelaufene Lease benötigt Abbruch/Abgleich
über das RMM, danach einen neuen Lauf.
Ein kompletter Snapshot-Resume über einen Agent-Neustart ist nicht implementiert.
Nach vollständig geschriebenem lokalem Manifest meldet der Agent dessen SHA-256
an den Controller. Dieser Nachweis bleibt auch nach einem späteren Uploadfehler oder
Abbruch erhalten. Ohne diese bestätigte Meldung wird eine fehlgeschlagene lokale
Kopie nicht zur Wiederherstellung angeboten. Ein laufender Auftrag muss zuerst
beendet oder abgeglichen werden.

Im kombinierten Modus kann ein bereits gespeicherter Upload-Checkpoint innerhalb
derselben noch gültigen Lease die Online-Übertragung fortsetzen. Dabei wird die
lokale Kopie geprüft und kein neues Image aufgenommen. Ein Absturz vor dem
Checkpoint oder eine abgelaufene Lease führt nicht zu einem automatischen Neustart.
Nach ausgeschöpften Wiederholungen bei vorübergehenden Transport-/Serverfehlern
behält der Agent den lokalen Checkpoint und versucht den Upload nach 30 Sekunden
wieder. Er erneuert vorher dieselbe Lease; im RMM bleibt der Lauf in Bearbeitung.
Dauerhafte Zugriffsfehler oder beschädigte lokale Daten führen zum Fehlerabschluss.
Ohne erreichbares RMM kann die Lease ablaufen und benötigt Betreiber-Abgleich.
Nur ein vollständig hochgeladenes Manifest führt zum Status `uploaded`. Eine
vollständig lokal abgeschlossene Sicherung im Modus `local` führt ausschließlich
zu `local_complete`. Auch lokale Sicherungen benötigen RMM und Controller für
Auftragsübernahme, Lease und Abschlussmeldungen; dies ist kein Offline-Scheduler.

## Betrieb und Fehlerbehandlung

- **HTTPS/Zertifikatsfehler:** Namen und Zertifikatskette prüfen. Bei privater PKI
  die passende CA hinterlegen; die Zertifikatsprüfung wird nicht abgeschaltet.
- **Verbindungstest schlägt fehl:** Control-Version, Erreichbarkeit, Token-Rolle
  und Mandant vergleichen. Ein Reader- oder Agent-Token ist kein Operator-Token.
- **Auftrag bleibt wartend:** Agent-Anbindung, exakte Agent-ID und Mandant prüfen.
  Die UI selbst führt keine Imagesicherung aus.
- **Speicherkonflikt:** Nach einer parallelen Änderung aktuelle Daten neu laden.
- **Schlüssel nicht verfügbar:** Dateipfad und Leserechte des RMM-Dienstes prüfen.
  Ohne Originalschlüssel lassen sich die verschlüsselten Tokens nicht entschlüsseln;
  nach einer Neuinitialisierung müssen gültige Tokens erneut eingegeben werden.

RMM-Datenbank und RMM-Schlüsseldatei zusammen in das Wiederherstellungskonzept
aufnehmen, aber getrennt schützen. Die Control-Metadatenbank und ihre Signatur- und
Client-Dateien benötigen eigene Sicherungen. Die aktuelle SQLite-Control-Instanz
bleibt ein einzelner Controller; mehrere Datenserver machen daraus kein
hochverfügbares Control-Cluster.

Diese Änderung enthält kein Deployment auf einen produktiven Server. Synthetische
Stream-/Kryptografie-Tests ersetzen keinen Image- und Restore-Test auf Windows,
LVM oder ZFS. Vor Produktiveinsatz einen vollständigen Wiederherstellungstest durchführen.

Lokale Recovery-Pakete und Controller-Manifeste werden durch atomare Hardlinks
publiziert. Das Ziel-Dateisystem muss dies unterstützen. Ein bestehendes Manifest
kann nur mit identischen Bytes wiederholt, niemals durch einen anderen Snapshot
ersetzt werden; eine nicht unterstützte NAS-Funktion führt zum Fehler statt zum
unsicheren Überschreiben.
