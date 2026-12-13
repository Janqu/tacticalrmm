# Server-Backup: Verschlüsselung, Offsite-Kopie und Wiederherstellung

`/usr/local/sbin/qdt-rmm-server-backup` (Quelle `server-backup.sh`, Timer
`qdt-rmm-server-backup.timer`) sichert PostgreSQL-Dumps, Rollen, Redis-Queue,
`/etc/qdt-rmm` (inklusive `api.env`), `/etc/letsencrypt`, nginx-/systemd-Konfiguration
und Binaries nach `/rmmbackups/native` – auf derselben Platte wie die Datenbank.
Ohne Empfänger ist das Backup **unverschlüsselt**: Jeder Lesezugriff auf diese Platte
(Snapshot, ausgebaute Disk, Proxmox-Backup des Containers) liefert sämtliche Secrets.

## Verhalten

| Konfiguration | Ergebnis |
|---|---|
| `BACKUP_AGE_RECIPIENT` und/oder `BACKUP_AGE_RECIPIENTS_FILE`, `age` installiert | `/rmmbackups/native/<UTC>.tar.age` |
| `age` fehlt oder kein age-Empfänger, `BACKUP_GPG_RECIPIENT` gesetzt | `/rmmbackups/native/<UTC>.tar.gpg` (nur Public-Key, kein symmetrisches gpg) |
| Empfänger gesetzt, aber kein passendes Werkzeug | Abbruch mit Fehler, **kein** Klartext-Backup |
| kein Empfänger | bisheriges Verzeichnis `<UTC>/` im Klartext plus Warnung auf stderr und im Journal (`logger -t qdt-rmm-server-backup`) |

Ablauf mit Verschlüsselung: Dumps und Archive werden wie bisher in einem
`0700`-Stage-Verzeichnis (`umask 077`) erzeugt und geprüft (`pg_restore --list`,
`tar -t`, `SHA256SUMS`), dann als ein `tar` direkt in `age`/`gpg` gestreamt. Nach
Erfolg und bei jedem Abbruch (EXIT-Trap) wird das Stage-Verzeichnis gelöscht; es bleibt
nur die verschlüsselte Datei. Restrisiko: Die Klartextblöcke wurden während des Laufs
auf die Platte geschrieben und nur gelöscht, nicht überschrieben. Während des Laufs
wird zusätzlich Platz für die verschlüsselte Kopie (Größe des letzten Backups) geprüft.

Aufbewahrung (`QDT_SERVER_BACKUP_KEEP`, Standard 2) zählt alte Klartextverzeichnisse und
neue `.tar.age`/`.tar.gpg`-Dateien gemeinsam. Vorhandene Klartext-Backups verschwinden
also erst nach `KEEP` erfolgreichen verschlüsselten Läufen; nach geprüftem Restore eines
verschlüsselten Backups können sie manuell gelöscht werden.

## Einrichtung

Schlüssel **nicht auf dem Server** erzeugen, sondern auf einem Admin-Rechner oder
offline:

```sh
age-keygen -o qdt-rmm-server-backup.key   # privater Schlüssel, offline aufbewahren
age-keygen -y qdt-rmm-server-backup.key   # gibt den öffentlichen Empfänger age1… aus
```

Auf dem Server (`apt install age`):

```sh
install -m 600 -o root -g root /dev/null /etc/qdt-rmm/server-backup.env
cat >/etc/qdt-rmm/server-backup.env <<'EOF'
# Ein oder mehrere öffentliche Empfänger, durch Leerzeichen getrennt
BACKUP_AGE_RECIPIENT=age1...
# optional zusätzlich: Datei mit einem Empfänger pro Zeile (age -R)
#BACKUP_AGE_RECIPIENTS_FILE=/etc/qdt-rmm/backup-recipients.txt
# Fallback ohne age: volle 40-stellige Fingerprints, Schlüssel im root-Keyring importiert
#BACKUP_GPG_RECIPIENT=0123456789ABCDEF0123456789ABCDEF01234567
# optional: Kommando, das den Pfad der verschlüsselten Datei als letztes Argument erhält
#BACKUP_OFFSITE_CMD=rclone copy --config /etc/qdt-rmm/rclone.conf
# falls der lokale Redis requirepass nutzt (redis-cli liest REDISCLI_AUTH)
#REDISCLI_AUTH=...
EOF
systemctl start qdt-rmm-server-backup.service && journalctl -u qdt-rmm-server-backup.service -n 20
ls -l /rmmbackups/native/
```

Die Datei muss root gehören und darf nicht gruppen-/weltschreibbar sein, sonst bricht
das Skript ab. Sie wird vom Skript selbst gelesen, damit auch `backup.sh` (via `sudo`)
dieselben Einstellungen nutzt. Mindestens einen zweiten Empfänger (zweiter Admin oder
Tresor-Schlüssel) eintragen, damit der Verlust eines Schlüssels nicht alle Backups
unlesbar macht.

## Offsite-Kopie

`BACKUP_OFFSITE_CMD` wird nur für verschlüsselte Backups ausgeführt, als
`sh -c "$BACKUP_OFFSITE_CMD \"$1\"" … <datei>`. Schlägt es fehl, bleibt das lokale
Backup erhalten, das Skript meldet eine Warnung und endet mit Exit-Code 1 (Unit
`failed`, Backup-Benachrichtigung greift). Ohne Verschlüsselung wird nie offsite kopiert.

## Schlüsselverwahrung

- Privater age-/gpg-Schlüssel nur offline (Passwortmanager/Tresor, ausgedrucktes
  Backup), **niemals** auf dem RMM-Server oder im selben Proxmox-Backup.
- Das Backup enthält `api.env` und `/etc/qdt-rmm`. Wer den Backup-Schlüssel besitzt,
  besitzt damit alle dort stehenden Secrets. Die Anhangs-/Backup-Control-Masterkeys
  (`QDT_ATTACHMENT_KEY` bzw. `QDT_ATTACHMENT_KEY_FILE`, `QDT_ATTACHMENT_OLD_KEYS`,
  `QDT_INVENTORY_ATTACHMENT_KEY_FILE`, `QDT_BACKUP_CONTROL_KEY_FILE`, z. B.
  `/etc/qdt-rmm/backup-control.key`) stehen direkt in `api.env` oder liegen in
  `/etc/qdt-rmm` und sind damit im Backup enthalten. Diese Masterkeys zusätzlich **getrennt** vom
  Backup-Schlüssel und vom Backup-Speicherort verwahren: Sie werden für die Wiederherstellung
  verschlüsselter Anhänge und Geräte-Backups benötigt und dürfen nicht allein am
  Server-Backup hängen.
- Schlüsselwechsel: neuen Empfänger eintragen, alten Schlüssel aufbewahren, bis alle damit
  verschlüsselten Backups (lokal und offsite) rotiert sind.

## Wiederherstellung

Entschlüsseln auf einem Restore-Host oder Admin-Rechner, nicht durch dauerhaftes Ablegen
des privaten Schlüssels auf dem Produktivserver:

```sh
ts=20261213T000000Z
mkdir -m 700 "/rmmbackups/native/$ts"
age -d -i qdt-rmm-server-backup.key "$ts.tar.age" | tar -x -C "/rmmbackups/native/$ts"
# gpg: gpg --decrypt "$ts.tar.gpg" | tar -x -C "/rmmbackups/native/$ts"
(cd "/rmmbackups/native/$ts" && sha256sum --check SHA256SUMS)
/usr/local/sbin/qdt-rmm-server-restore-check "/rmmbackups/native/$ts"
```

`qdt-rmm-server-restore-check` erwartet wie bisher ein entpacktes Verzeichnis unter
`/rmmbackups/native/`. Das entpackte Verzeichnis ist Klartext: nach der Prüfung bzw. dem
Restore wieder löschen. Weitere Restore-Schritte (Rollen, Dumps, `runtime.tar.gz`) wie in
[PYTHON_RETIREMENT_2026-10-28.md](PYTHON_RETIREMENT_2026-10-28.md#backup-und-wiederherstellung).

## Tests

`go test ./deploy -run TestServerBackup` führt das Skript mit Ersatzwerkzeugen für
PostgreSQL/Redis/systemd aus: age-Roundtrip mit Wegwerfschlüssel inklusive Offsite-Hook,
gpg-Fallback mit fehlschlagendem Offsite-Hook (Backup bleibt, Exit ≠ 0) und Abbruch ohne
Klartext, wenn ein Empfänger gesetzt, aber kein Werkzeug vorhanden ist. Ohne `age`/`gpg`
im `PATH` werden die jeweiligen Tests übersprungen.
