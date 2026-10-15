# USB-Steuerung — 2026-10-12

Windows-Agents können angeschlossene USB-Geräte listen und per RMM
einzeln oder als Speicher-Klasse sperren/freischalten.

## Komponenten

| Schicht | Inhalt |
|---------|--------|
| Agent (`../rmmagent`) | NATS `usb_list` / `usb_action`; PnP + USBSTOR-Policy |
| API | `GET/POST /agents/:agent_id/usb/` mit Recht `can_manage_usb` |
| UI | Assets → USB (`USBDevices.vue`) |
| DB | Migration `030_usb_control.sql` (`accounts_role.can_manage_usb`) |

## Deploy

1. Migration anwenden (lokal Compose):

```bash
go run ./api/go/cmd/upgrade-database/main.go -apply
```

2. API mit dem neuen `agent_usb.go` und Role-Feld neu bauen/starten.

3. Frontend neu bauen (Assets-Tab + Rollen-Checkbox).

4. Agent aus dem Sibling-Checkout bauen und ausrollen:

```bash
go run ./api/go/cmd/build-agents/main.go --source ../rmmagent
```

5. Rolle: **USB-Geräte anzeigen und sperren** aktivieren (oder Superuser).

## Verhalten

- Live-Liste aller USB-/USBSTOR-PnP-Geräte (nicht nur Host-Controller).
- Einzelgerät: Sperren / Freischalten.
- **Alle Speichermedien sperren**: setzt `USBSTOR` Start=4 und deaktiviert
  aktuelle Speichergeräte; gilt auch für neu eingesteckte Sticks.
- **Alle Speichermedien freischalten**: Start=3 + Enable der Speichergeräte.
- **Policy erneut anwenden** (`enforce`): stellt den gewünschten Zustand wieder her.
- Persistenz: gewünschter Zustand in `HKLM\SOFTWARE\TacticalRMM\UsbStorageBlocked`;
  Agent wendet ihn beim Start erneut an.
- Audit: jede USB-Aktion wird als `usb_action` geloggt.
- Bulk: FileBar → **Bulk USB-Steuerung** (`mode=usb`, Windows-only).
- UI-Filter: Nur Speicher / Hubs+HID ausblenden.
- Tastatur/Maus/Hubs bleiben bei Bulk-Aktionen geschützt.
- Nur Windows; Linux/macOS erhalten HTTP 400.

## Verifikation

```bash
cd ../rmmagent && go test ./agent -run 'USB|IsUSB|Powershell'
cd api/go && go test ./internal/httpapi -run 'USB|ExecuteUSB'
```

Smoke: Agent öffnen → Assets → USB → Liste laden → ein Gerät sperren →
„Alle Speichermedien sperren“ → Status „USB-Speicher blockiert: ja“.

## Erweiterung — 2026-10-14

Vier Ausbauschritte; Policy bleibt pro Agent gespeichert (keine serverseitige
Verteilung).

### 1. Wildcard- und VID/PID-Regeln

Regeln für `allow_device` / `block_device` / `allow_port` dürfen jetzt `*`
enthalten, und eine Regel ohne Backslash matcht als Teilstring:

| Regel | Trifft |
|-------|--------|
| `VID_0951&PID_1666` | jeden Stick dieses Modells, unabhängig von der Seriennummer |
| `USB\VID_0951&PID_1666*` | gleiches Modell, Präfix-Match auf die Instance-ID |
| `USB\VID_0951&PID_1666\0012AB34` | genau dieses Gerät (wie bisher) |

Damit bleibt ein Ersatzstick desselben Modells freigegeben. Das Gerät liefert
zusätzlich `vendor_id`, `product_id` und `serial`.

Die API lehnt Regeln mit Komma, Semikolon, Zeilenumbruch, Steuerzeichen oder
über 255 Zeichen ab — der Agent splittet Regellisten an genau diesen Zeichen.

### 2. Schreibschutz statt Komplettsperre

- Aktion `set_write_protect` mit `{"enabled": true|false}` setzt
  `HKLM\SYSTEM\CurrentControlSet\Control\StorageDevicePolicies\WriteProtect`.
- Der Zustand steckt in der Policy (`UsbWriteProtect`) und wird bei `enforce`
  und beim Agent-Start erneut angewendet.
- `usb_list` liefert `write_protect` und `write_protectable`.
- Bulk: `usbAction` `write_protect_on` / `write_protect_off` (Windows-only).

### 3. USB-Events und Historie

- Der Agent pollt alle 60 s (`usbMonitorInterval`), vergleicht mit dem letzten
  Stand und meldet `connected` / `removed` / `blocked` an
  `POST /api/v3/usbevents/`. Der erste Lauf füllt nur den Snapshot.
- Neu eingesteckte Geräte, die die Policy verbietet, werden dabei sofort
  deaktiviert und als `blocked` gemeldet.
- Historie: `GET /agents/:agent_id/usb/events/` (Recht `can_manage_usb`),
  neueste 200 Einträge. Aufbewahrung 90 Tage, aufgeräumt beim Schreiben.
- Migration `039_usb_events.sql` (`go_usb_event`), in `compose.yaml` gemountet.

### 4. Linux-Agents

- `agent/usb_linux.go` liest `/sys/bus/usb/devices` (`idVendor`, `idProduct`,
  `serial`, `bInterfaceClass`, `authorized`) und sperrt per
  `authorized` = `0`.
- Instance-IDs haben die Windows-Form (`USB\VID_xxxx&PID_yyyy\SERIAL`), damit
  eine Regel auf beiden Plattformen passt.
- Policy liegt in `/etc/tacticalagent-usb-policy.json` (0600). sysfs-Autorisierung
  übersteht keinen Reboot, deshalb wird die Policy beim Agent-Start erneut
  angewendet.
- Kein Schreibschutz unter Linux: `set_write_protect` antwortet mit HTTP 400.
- macOS/FreeBSD bleiben Stub (HTTP 400).

### Deploy-Schritte

1. `go run ./api/go/cmd/upgrade-database/main.go -apply` (Migration 039).
2. API neu bauen (`agent_usb.go`, `agent_usb_events.go`, `agents_bulk.go`).
3. Agents neu bauen und ausrollen (Monitor + Linux-Support).

Noch offen (nicht umgesetzt): UI für Schreibschutz, Event-Historie und
Wildcard-Regeln; Alarme auf `blocked`-Events.

### Verifikation

```bash
cd ../rmmagent && go test ./agent -run 'USB|DiffUSB|ParseUSB|ApplyUSBRule'
cd ../rmmagent && GOOS=linux go test -c -o /tmp/agent-linux.test ./agent   # Linux-Tests im Container
cd api/go && go test ./internal/httpapi -run 'USB' && go test ./cmd/upgrade-database ./deploy
```

## Überwachung — 2026-10-15

### Alarm auf blockierte Geräte

- Ein Event mit `action=blocked` legt einen Alarm in `alerts_alert` an
  (`alert_type='usb'`, `severity='warning'`, Meldung mit Hostname,
  Gerätename und Instance-ID) und stellt ihn über
  `enqueueMatrixAlert` in die Matrix-Zustellung.
- Dedupe über `go_usb_event.alert_id`: existiert für dasselbe
  `agent_id` + `instance_id` schon ein unaufgelöster `usb`-Alarm, wird
  kein zweiter angelegt und nichts erneut benachrichtigt — das neue
  Event hängt nur am bestehenden `alert_id`. Ein wiederholt
  eingesteckter, gesperrter Stick erzeugt also eine Alarmkette, nicht
  hundert Alarme.
- `action=removed` löst den offenen Alarm des Geräts auf
  (`resolved`, `resolved_on`, Meldung um „Gerät wurde entfernt.“
  ergänzt) und schickt die Entwarnung. Danach beginnt für dasselbe
  Gerät ein neuer Alarmzyklus.
- Event-Schreiben, Alarmwechsel und Zustellung laufen in **einer**
  Transaktion.

### Snapshot und Offline-Ansicht

- Der Agent liefert an `POST /api/v3/usbevents/` zusätzlich
  `devices`, `policy`, `storage_blocked`, `write_protect` und
  `write_protectable`; `events` ist jetzt optional (ein Tick ohne
  Änderung meldet nur den Snapshot).
- Der Snapshot landet normalisiert in `agents_agent.usb_snapshot`
  (jsonb) inklusive `reported_at` (RFC3339 UTC). Es werden nur bekannte
  Felder übernommen, maximal 200 Geräte und 200 Regeln pro Liste,
  Strings auf 255 Zeichen gekürzt und von Steuerzeichen befreit.
- `GET /agents/:agent_id/usb/` antwortet bei nicht erreichbarem Agent
  mit dem gespeicherten Snapshot plus `"offline": true` statt
  „Unable to contact the agent“. Ohne Snapshot bleibt die alte
  Fehlerantwort.

### Bulk-Regeln

`mode=usb` akzeptiert neben `disable_all`, `enable_all`, `enforce`,
`write_protect_on` und `write_protect_off` jetzt auch `allow_device`,
`block_device`, `remove_allowed_device`, `remove_blocked_device`,
`allow_port` und `remove_allowed_port`. Diese Aktionen brauchen das
Pflichtfeld `usbInstanceId` (geprüft mit derselben Regel-Validierung
wie Einzelaktionen) und laufen auf Windows **und** Linux; nur
`write_protect_*` bleibt Windows-only.

### Migration 040

`040_usb_monitor.sql`: `go_usb_event.alert_id` (FK auf `alerts_alert`,
`ON DELETE SET NULL`), `agents_agent.usb_snapshot` (jsonb) und ein
partieller Index `go_usb_event_alert`. In `compose.yaml` gemountet und
in `cmd/upgrade-database` registriert.

```bash
go run ./api/go/cmd/upgrade-database/main.go -apply
cd api/go && go test ./internal/httpapi -run 'USB' && go test ./cmd/upgrade-database ./deploy
```

Noch offen: UI für Alarmliste/Offline-Kennzeichnung und
Bulk-Regelfeld; E-Mail/SMS-Kanäle nutzen wie bisher den Python-Pfad.
