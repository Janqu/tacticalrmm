# VSS-Schattenkopien für Dateisicherungen

Ein Backup-Profil mit `vss_mode: required` sichert aus einer Volumeschattenkopie
statt aus den Live-Dateien. Offene Dateien werden damit konsistent gelesen. Es
gibt **keinen Rückfall auf Live-Dateien**: kann der Agent keine Schattenkopie
anlegen, bricht der Lauf ab, statt eine inkonsistente Sicherung zu erzeugen.

## Fähigkeitskette

1. Die API fragt den Agenten vor dem Lauf `{"func":"backup_capabilities"}` ab
   (`api/go/internal/httpapi/backup_vss.go`) und verlangt `backup_vss == true`.
2. Der Agent meldet die Fähigkeit in `agent/rpc.go` aus `backupVSSAvailable()`.
3. `backupVSSAvailable()` prüft ausschließlich, ob `diskshadow.exe` existiert
   (`agent/backup_vss_windows.go`), zuerst unter `Sysnative` für 32-Bit-Agenten
   auf 64-Bit-Windows, dann unter `System32`.

Scheitert einer dieser Schritte, antwortet die API mit 409 und dem Hinweis, den
Agenten zu aktualisieren.

## Wichtig: diskshadow gibt es nur auf Windows Server

`diskshadow.exe` ist eine Windows-Server-Komponente. Auf Windows 10 und 11 ist
sie nicht vorhanden und **nicht nachinstallierbar**. Dort führt auch ein
aktueller Agent zu 409 — die Meldung „Bitte Agent aktualisieren“ trifft in
diesem Fall nicht zu. Für solche Geräte bleiben drei Wege:

- Profil ohne VSS betreiben (`vss_mode: off`) und akzeptieren, dass offene
  Dateien übersprungen oder inkonsistent gelesen werden.
- Native Quellen verwenden: Datenbank-Dumps, Windows-Systemimage und ZFS
  erzeugen ihre eigenen konsistenten Sicherungen, siehe
  [Native Backups](NATIVE_BACKUP.md). Diese laufen bewusst mit `vss_mode: off`.
- Im Agenten einen zweiten VSS-Pfad ohne `diskshadow` ergänzen. Das ist nicht
  umgesetzt. `Win32_ShadowCopy.Create` funktioniert auf Client-Editionen, ist
  aber ohne Writer-Koordination nur absturzkonsistent; app-konsistent wäre nur
  die VSS-COM-Schnittstelle (`IVssBackupComponents`).

## Diagnose auf dem Gerät

`windows/vss-readiness.ps1` stellt fest, welche der möglichen Ursachen vorliegt,
und behebt die behebbaren. Als Administrator oder über den Script Manager
(Shell: PowerShell) ausführen:

| Aufruf | Wirkung |
| --- | --- |
| `vss-readiness.ps1` | nur prüfen und berichten, keine Änderung |
| `-Apply` | VSS und swprv von `Disabled` auf `Manual`, gestoppte Dienste starten |
| `-TestSnapshot` | flüchtige Testschattenkopie über diskshadow anlegen |
| `-Json` | Ergebnis als eine Zeile JSON |
| `-SelfTest` | nur die Bewertungslogik prüfen, läuft auch ohne Windows |

Exitcodes: `0` fähig, `1` behebbar (Dienst deaktiviert, Agent fehlt oder
gestoppt), `2` auf dieser Windows-Edition nicht erreichbar, `3` die Prüfung
selbst ist fehlgeschlagen. Schattenspeicher-Grenzen werden nur berichtet und nie
verändert, weil `vssadmin resize shadowstorage` vorhandene Schattenkopien
verwerfen kann.

Referenzen: [diskshadow](https://learn.microsoft.com/en-us/windows-server/administration/windows-commands/diskshadow),
[Win32_ShadowCopy.Create](https://learn.microsoft.com/en-us/windows/win32/vss/win32-shadowcopy-create-method),
[Volume Shadow Copy Service](https://learn.microsoft.com/en-us/windows-server/storage/file-server/volume-shadow-copy-service).
