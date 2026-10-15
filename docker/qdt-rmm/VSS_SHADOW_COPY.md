# VSS-Schattenkopien für Dateisicherungen

Im Backup-Profil unter **Schattenkopie und Ziel** aktivieren („Aus Schattenkopie
sichern (VSS)“).

Ein Backup-Profil mit `vss_mode: required` sichert aus einer Volumeschattenkopie
statt aus den Live-Dateien. Offene Dateien werden damit konsistent gelesen. Es
gibt **keinen Rückfall auf Live-Dateien**: kann der Agent keine Schattenkopie
anlegen, bricht der Lauf ab, statt eine inkonsistente Sicherung zu erzeugen.

## Fähigkeitskette

1. Die API fragt den Agenten vor dem Lauf `{"func":"backup_capabilities"}` ab
   (`api/go/internal/httpapi/backup_vss.go`) und verlangt `backup_vss == true`.
2. Der Agent meldet die Fähigkeit in `agent/rpc.go` aus `backupVSSAvailable()`.
3. `backupVSSAvailable()` ist wahr, sobald **einer** der beiden Requester
   vorhanden ist.

| Requester | Vorhanden auf | Wie der Agent den Snapshot anlegt |
| --- | --- | --- |
| `diskshadow.exe` | Windows Server | flüchtiges Snapshot-Set ohne Writer (`set context volatile nowriters`), gehalten von einem Hilfsprozess |
| `Win32_ShadowCopy` über `powershell.exe` | jedes Windows, auch 10/11 | `Create(Volume,'ClientAccessible')`, Writer nehmen am Freeze teil, Snapshot wird nach dem Lauf gelöscht |

Gelesen wird in beiden Fällen direkt über den Gerätepfad
`\\?\GLOBALROOT\Device\HarddiskVolumeShadowCopyN`. Es wird nichts gemountet,
weil der Agent beim Einlesen keinen Reparse-Punkten folgt und Verknüpfungen in
Quellpfaden ausdrücklich abweist.

Die 409-Antwort nennt, welche der drei Ursachen vorliegt: Agent antwortet nicht
(nicht erreichbar oder zu alt), Agent meldet keinen Requester, oder der Modus
bzw. das Agent-Messaging ist nicht konfiguriert.

## Windows 10/11: diskshadow fehlt dort immer

`diskshadow.exe` ist eine Windows-Server-Komponente und auf Client-Editionen
nicht vorhanden und nicht nachinstallierbar. Das ist kein Fehler und kein
Grund für ein Agent-Update: der Agent benutzt dort den
`Win32_ShadowCopy`-Pfad. Voraussetzungen auf dem Gerät:

- Windows PowerShell 5.1 (`System32\WindowsPowerShell\v1.0\powershell.exe`);
  `pwsh` 7 zählt nicht, der Agent ruft `powershell.exe`.
- Dienste `VSS` und `swprv` nicht deaktiviert.
- Agent-Dienst `tacticalrmm` läuft und ist ein Build mit diesem Pfad.

Grenzen dieses Pfads: `Win32_ShadowCopy.Create` unterstützt nur den Kontext
`ClientAccessible`. Die Schattenkopie ist damit persistent, der Agent löscht sie
nach dem Lauf und räumt nach einem Absturz beim nächsten Lauf nur die selbst
angelegten IDs auf (`backup/vss-shadows.json`). Writer nehmen am Freeze teil,
es ist aber keine writer-koordinierte Sicherung mit `BackupComplete`: laufende
Datenbanken gehören weiter in eine native Export-Quelle, siehe
[Native Backups](NATIVE_BACKUP.md). Client-Editionen begrenzen außerdem die
Anzahl der Schattenkopien je Laufwerk.

## Diagnose auf dem Gerät

`windows/vss-readiness.ps1` stellt fest, welche der möglichen Ursachen vorliegt,
und behebt die behebbaren. Als Administrator oder über den Script Manager
(Shell: PowerShell) ausführen:

| Aufruf | Wirkung |
| --- | --- |
| `vss-readiness.ps1` | nur prüfen und berichten, keine Änderung |
| `-Apply` | VSS und swprv von `Disabled` auf `Manual`, gestoppte Dienste starten |
| `-TestSnapshot` | flüchtige Testschattenkopie über diskshadow anlegen (nur mit diskshadow) |
| `-Json` | Ergebnis als eine Zeile JSON |
| `-SelfTest` | nur die Bewertungslogik prüfen, läuft auch ohne Windows |

Exitcodes: `0` fähig über diskshadow, `1` behebbar (Dienst deaktiviert, Agent
fehlt oder gestoppt, oder `shadow-via-powershell`: Pfad vorhanden, hängt am
Agent-Build), `2` kein Requester vorhanden, `3` die Prüfung selbst ist
fehlgeschlagen. Ob der installierte Agent den `Win32_ShadowCopy`-Pfad kennt,
kann das Skript nicht sehen; das entscheidet die Fähigkeitsantwort im RMM. Schattenspeicher-Grenzen werden nur berichtet und nie
verändert, weil `vssadmin resize shadowstorage` vorhandene Schattenkopien
verwerfen kann.

Referenzen: [diskshadow](https://learn.microsoft.com/en-us/windows-server/administration/windows-commands/diskshadow),
[Win32_ShadowCopy.Create](https://learn.microsoft.com/en-us/windows/win32/vss/win32-shadowcopy-create-method),
[Volume Shadow Copy Service](https://learn.microsoft.com/en-us/windows-server/storage/file-server/volume-shadow-copy-service).
