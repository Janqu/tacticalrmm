# systemd-Härtung und Umzug von `api.env`

Betroffen: `rmm-go-callbacks.service`, `qdt-backup-monitor.service`,
`qdt-backup-notify.service` (dieses Verzeichnis) und
`deploy/wazuh/qdt-rmm-connector.service` (Wazuh-Manager).

## Was sich ändert

- Umgebungsdatei `/root/rmm-go-trial-20260927/api.env` → `/etc/qdt-rmm/api.env`,
  `root:root`, Modus `0600`. systemd liest `EnvironmentFile=` als PID 1, bevor es auf
  `tactical` wechselt; das Dienstkonto braucht und bekommt keinen Lesezugriff. Damit
  können auch vom Dienst gestartete Prozesse die Secrets nicht von der Platte lesen.
- `ProtectSystem=strict`, `ProtectHome=yes`, `PrivateTmp`, `PrivateDevices`,
  `NoNewPrivileges`, leeres `CapabilityBoundingSet=`, `RestrictAddressFamilies=AF_UNIX
  AF_INET AF_INET6`, `ProtectKernel*`, `ProtectControlGroups`, `ProtectClock`,
  `ProtectHostname`, `RestrictNamespaces`, `RestrictRealtime`, `RestrictSUIDSGID`,
  `LockPersonality`, `SystemCallArchitectures=native`.
  `ProtectHome=yes` verbirgt `/root` und `/home` – deshalb gehören Umzug und Härtung
  zusammen. Der Callback-Dienst lauscht auf `127.0.0.1:18086` (> 1024), braucht also
  keine Capability.
- Schreibbar bleibt für `rmm-go-callbacks` nur `/var/lib/qdt-rmm` und
  `/opt/tactical/reporting/assets` (Service-Desk-/MDM-Einstellungen, Report-Assets; fehlende
  Pfade werden ignoriert). Die Backup-Wächter schreiben nichts auf die Platte.
- Wazuh-Connector: läuft nicht mehr als root, sondern als `qdt-rmm-connector` mit
  Zusatzgruppe `wazuh`. `config.json` bleibt `root:root 0600` und wird per
  `LoadCredential=` übergeben; `StateDirectory=` übernimmt `/var/lib/qdt-rmm-connector`
  und setzt beim ersten Start den Eigentümer um.

## Umstellung bestehender Server (RMM)

Alte Datei erst nach erfolgreicher Prüfung entfernen.

```sh
# 1. Neue Datei anlegen. Existiert /etc/qdt-rmm/api.env schon (Policy-Sync), vorher
#    vergleichen: die vollständige api.env ist eine Obermenge derselben Werte.
diff /root/rmm-go-trial-20260927/api.env /etc/qdt-rmm/api.env || true
install -D -m 600 -o root -g root /root/rmm-go-trial-20260927/api.env /etc/qdt-rmm/api.env

# 2. Keine Datei aus api.env/callbacks.env darf unter /root oder /home liegen
#    (ProtectHome=yes). Treffer zuerst nach /etc/qdt-rmm verschieben.
grep -nE '=(/root|/home)/' /etc/qdt-rmm/api.env /etc/qdt-rmm/callbacks.env /etc/rmm-go-*.env || echo ok

# 3. Alle Units und Drop-ins mit dem alten Pfad finden – auch solche, die nicht im
#    Repository liegen (Haupt-API, Installer, Service Desk, Patch-/Live-Status-API).
grep -rl /root/rmm-go-trial-20260927/api.env /etc/systemd/system
#    Für jede Fundstelle: Sicherung anlegen, Pfad ersetzen.
#    cp -a UNIT UNIT.bak-$(date +%Y%m%d) && sed -i 's#/root/rmm-go-trial-20260927/api.env#/etc/qdt-rmm/api.env#' UNIT

# 4. Gehärtete Units aus diesem Verzeichnis installieren.
install -m 644 rmm-go-callbacks.service qdt-backup-monitor.service qdt-backup-notify.service /etc/systemd/system/
systemctl daemon-reload
systemctl restart rmm-go-callbacks.service
systemctl start qdt-backup-monitor.service qdt-backup-notify.service

# 5. Prüfen
systemctl is-active rmm-go-callbacks.service
journalctl -u rmm-go-callbacks.service -u qdt-backup-monitor.service -u qdt-backup-notify.service --since -10min
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:18086/   # HTTP-Status, nicht 000
systemd-analyze security rmm-go-callbacks.service | tail -1
```

Weitere Drop-ins in `/etc/systemd/system/rmm-go-callbacks.service.d/` bleiben gültig;
setzt eines davon `NATS_AUTH_CONFIG`, `QDT_MDM_SETTINGS_DIR` oder
`REPORTING_ASSETS_BASE_PATH` außerhalb der freigegebenen Pfade, dafür ein Drop-in mit
`ReadWritePaths=…` ergänzen. `Read-only file system` im Journal zeigt genau diesen Fall.

Rückweg: alte Unit-Datei aus der Sicherung (bzw. `git show <vorher>:…`) zurückkopieren,
`systemctl daemon-reload`, Dienst neu starten. Die alte Datei unter `/root` bleibt bis
dahin unverändert. Erst nach einigen Tagen ohne Fehler und einem erfolgreichen
Server-Backup entfernen (`shred -u /root/rmm-go-trial-20260927/api.env`). Das Server-Backup
enthält `/etc/qdt-rmm` bereits; der alte Pfad steht nur für den Übergang noch in der Liste.

## Umstellung Wazuh-Manager (Connector)

```sh
getent group wazuh || echo 'Gruppe heißt ossec: SupplementaryGroups=ossec per Drop-in setzen'
useradd --system --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin qdt-rmm-connector
install -m 755 qdt-rmm-connector.py /usr/local/sbin/qdt-rmm-connector.py
install -m 644 qdt-rmm-connector.service /etc/systemd/system/
systemctl daemon-reload
systemctl start qdt-rmm-connector.service
journalctl -u qdt-rmm-connector.service -n 20
ls -ld /var/lib/qdt-rmm-connector    # jetzt qdt-rmm-connector, 0700
```

`/etc/qdt-rmm-connector/config.json` bleibt unverändert (`root:root 0600`). Benötigt
systemd ≥ 247 (`LoadCredential=`). Fehlt `CREDENTIALS_DIRECTORY`, liest das Skript wie
bisher direkt aus `/etc/qdt-rmm-connector/` – dann muss es dort lesbar sein.
