# RMM-Härtung – 4. Oktober 2026

Produktionsserver: `142.132.165.65`, `rmm.q-dt.de` / `api.q-dt.de`.
Abschlussprüfung gegen 17:00 UTC. Ausgangspunkt:
[Sicherheitsprüfung](SECURITY_AUDIT_2026-10-04.md).

Der nachstehende Stand ist produktiv verifiziert. Die Härtung ist noch nicht
vollständig abgeschlossen; insbesondere Recovery, Löschschutz und administrative
Zugangsbegrenzungen bleiben offen. Kein Nachweis vollständiger Angriffssicherheit
oder einer erfolgreichen Wiederherstellung aller Sicherungsarten.

## Umgesetzt

| Bereich | Änderung und Nachweis |
|---|---|
| Host-Firewall | Persistente nftables-Tabelle `inet qdt_rmm_security`, systemd-Dienst `qdt-rmm-firewall` aktiv und aktiviert. IPv4 und IPv6 mit expliziten Freigaben. |
| Direkte Zusatzdienste | TCP 1024, 3000, 4430, 6888, 8000 und 18018 von außen gesperrt; UDP 6771/6888 gesperrt. Insbesondere direkter HTTP-Basic-Zugang auf 8000 und Grafana auf 3000 nicht mehr öffentlich erreichbar. |
| Docker | Eigene Forward-Regeln begrenzen neue externe Verbindungen auf die vorhandenen RustDesk-Ports; Docker-Netze und interne Kommunikation erhalten. |
| Kapazität | Acht einzeln geprüfte, fehlgeschlagene Build-Container ohne Mounts entfernt, zuvor geänderte Quelldateien archiviert. Ausschließlich alte, unreferenzierte Images bereinigt. Keine Volumes gelöscht. Root-Dateisystem jetzt 71 % belegt / 43 GB frei, zuvor 97 % / 4,6 GB frei. |
| Speicheralarm | Check 29 auf RMM-Agent 470 für `/`: Warnung unter 20 % frei, Fehler unter 10 %, zwei Fehlläufe vor Alarm. Bestehendem Matrix-Kanal zugeordnet. Letztes verifiziertes Ergebnis `passing`, 16:56:45 UTC. Keine künstliche Störung und keine Testnachricht ausgelöst; Matrix-Empfang dieses neuen Checks daher nicht Ende-zu-Ende bestätigt. |
| Paketpflege | Neun verfügbare Pakete aktualisiert: Caddy, CrowdSec, Nginx, Wazuh-Agent und PostgreSQL-Komponenten. PostgreSQL-Dump und Konfigurationen zuvor gesichert; Dienst- und API-Prüfungen erfolgreich. |
| NATS-Agentenzugänge | 602 Agententoken in der generierten Broker-Datei durch bcrypt-Verifier ersetzt. Token und gerätespezifische Berechtigungen erhalten. Provisioner schreibt dauerhaft Hashes. |
| NATS-Dienstzugang | Eigenes zufälliges 256-Bit-Kennwort erzeugt und alle drei nachgewiesenen Verbraucher gemeinsam umgestellt: Go-API, NATS-Synchronisation und Go-`nats-api`. Anwendungsschlüssel für Signaturen/Verschlüsselung nicht verändert. Insgesamt 603 von 603 Broker-Einträgen gehasht, null Klartextkennwörter in der aktiven Broker-Auth-Datei. |
| Manuelle Agent-Updates | API lädt das HTTPS-Manifest der konfigurierten Version, prüft Version, Dateinamen, Größe und SHA-256-Werte und übermittelt den Paket-Hash. Fehlender Manifest-/Paketnachweis verhindert die betreffende Beauftragung. Keine tatsächlichen Agent-Updates bei den Produktionstests ausgelöst. |

Zufällige Agententoken (160 Bit) und der neue zufällige Dienstzugang (256 Bit)
verwenden bcrypt-Kostenfaktor 4. Normale Kennwörter behalten den Standardfaktor.
Hintergrund: Faktor 10 führte beim früheren Betrieb mit Hunderten gleichzeitigen
Reauthentifizierungen zu Timeouts. Ein isolierter Test mit 603 Testkonten und
Verbindungen prüfte Anmeldung sowie Reload mit neuen Hash-Salts: 30 von 30
zusätzlichen Handshakes erfolgreich, maximal 813 ms. Kein Test mit fremden
Agentenberechtigungen und keine Agentenbefehle dabei ausgeführt.

## Prüfungen und Release

- Produktions-Smoke-Test: elf authentifizierte Leseendpunkte einschließlich
  Agenten/Versionen, MDM und Backup; anonymer Zugriff jeweils abgewiesen.
- Update-Endpunkt: leere autorisierte Auswahl 200, anonym 401, ungültige Version
  400; keine Update-Jobs hinzugefügt.
- NATS nach Rotation: 20 Dienst- und fünf Agentenanmeldungen erfolgreich, ohne
  Befehle oder Subscriptions. 135 Geräte meldeten sich nach dem Release erneut;
  RMM-Agent zuletzt um 16:58:26 UTC. Das ist keine Aussage über alle 602 Geräte.
- Go-Regressionstests für Manifestprüfung, Update-Berechtigungen, Kundenumfang,
  Deduplizierung und Hash-Übermittlung erfolgreich, einschließlich PostgreSQL-
  Tests im Produktionsquellstand. Provisioner-Regressionstests erfolgreich.
- API, NATS, NATS-API, Synchronisation, Firewall sowie Backup-Schedule-,
  Backup-Retention- und Policy-Sync-Timer nach Release aktiv.
- Rückfalltimer nach erfolgreichen Prüfungen deaktiviert. Lokale Testdatenbank
  anschließend gestoppt. `git diff --check` ohne Fehler.

Externer TCP-Test nach Firewalländerung:

- Erreichbar: 22, 80, 443, 4433, 6556, 21115–21117.
- Gesperrt: 1024, 3000, 4430, 5432, 6379, 6888, 8000, 18018, 18083.
- Keine separate externe IPv6- oder UDP-Prüfung; die Regeln erfassen beide
  IP-Familien, die Außenmessung bestätigt ausschließlich IPv4/TCP.

API-Build aus dem exakten Produktionsstand
`ignore/backup-production-20261003/api`, nicht aus einem abweichenden Root-Build.
Änderungen zusätzlich in `api/go` und `output/qdt-rmm-go` nachgeführt.

| Live-Datei | SHA-256 |
|---|---|
| `/opt/rmm-go-trial/api` | `d67c6c0209812cb08325dc12a8d41561203e6c993785a77f8b510e6cda52cca3` |
| `/opt/rmm-go-trial/nats-sync` | `738373860b16b92efe1f7fbc5b867c3f8ee72b92aacca294134f1061deaf89e8` |

## Offen: erforderliche Betreiberangaben

| Entscheidung | Warum noch offen / nächste Arbeit |
|---|---|
| Feste Admin-IP-Adressen oder VPN-Netze | SSH 22 und die HTTPS-Verwaltungsoberfläche bleiben erreichbar, bis ein getesteter erlaubter Zugangsweg feststeht. Persönliche SSH-Konten und Einschränkung des Root-Logins anschließend mit Notfallzugang umsetzen. |
| Tatsächliche Checkmk-Quelladressen | TCP 6556 weiterhin freigegeben. DNS-Zieladressen sind kein verlässlicher Nachweis der ausgehenden Monitoring-Adresse; keine geratenen Freigaben setzen. |
| Nutzung der privilegierten Schlüssel `mcp`, `mcp2`, `ai-chat-29` | Ablauf, Rotation und minimale Rechte pro Integration stehen aus. Insgesamt zwölf Schlüssel ohne Ablauf; vorhandene Probe-Integrationen nicht blind deaktiviert. Rollen-/Bulk-Rechte der sieben Dashboard-Nutzer ebenfalls noch prüfen. |
| Getrennter Ablageort für Recovery-Pakete und Kennwörter | Aktive Backup-Profile 1 und 2 weiterhin ohne Produktions-Recovery-Paket. Ablage außerhalb dieses Servers, Kennwort getrennt und Wiederherstellung auf Ersatzsystem abnehmen. Keine Kennwörter im Chat anfordern. |
| Unveränderliche Aufbewahrung: 14, 30 oder 90 Tage | Bestehendes Hetzner-Ziel `dokuqdt` ohne Object Lock. Vorschlag eines getrennten RMM-Buckets mit 30 Tagen COMPLIANCE vorbereitet, aber nicht aktiviert: irreversibler Löschschutz und zusätzliche Kosten benötigen die Aufbewahrungsentscheidung. |

Hetzner erlaubt die Aktivierung von Object Lock nur bei der Bucket-Erstellung.
Ein neuer Bucket ist erforderlich; bestehende Daten dürfen nicht durch bloßes
Umschalten des Speicherziels von ihren Restore-Pfaden getrennt werden.
[Hetzner: Object Lock und Retention](https://docs.hetzner.com/storage/object-storage/howto-protect-objects/protect-object-lock-retention/).
Vor Umschaltung sind Übertragung, Objektvollständigkeit, Upload-Kompatibilität,
Zugangstrennung und Restore einschließlich Recovery-Schlüsseln zu prüfen.

## Weitere verbleibende technische Arbeit

- Die neue SHA-256-Prüfung betrifft den manuellen API-Updatepfad. Sie ersetzt
  keine kryptografisch signierten Manifeste mit einem im Agenten verankerten
  öffentlichen Schlüssel. Alte ausstehende Jobs wurden nicht umgeschrieben;
  andere Updatepfade und ältere Agenten sind nicht pauschal abgesichert.
- Unabhängige Alarmierung für ausbleibende Backups und echte Restore-Proben der
  produktiv eingesetzten Image-/Datenbank-/ZFS-Sicherungen fehlen weiterhin.
  Integritätsprüfungen allein beweisen keine Wiederherstellbarkeit.
- Externer manipulationsgeschützter Audit-Export nicht nachgewiesen. Der aktive
  Wazuh-Agent allein belegt das nicht. Bestehende TOTP-Einrichtung ersetzt keine
  Prüfung phishingresistenter Anmeldung oder zusätzlicher Freigaben für Massenaktionen.
- Mesh-Port 4433 wegen möglicher MPS/AMT-Nutzung erhalten; Nutzung vor weiterer
  Einschränkung klären. Kein vollständiger Penetrationstest oder Fleet-Audit.

## Rückfall und Betriebsartefakte

Root-geschützte Verzeichnisse auf dem Server:

- `/root/qdt-security-20261004/firewall`: vorherige Regeln, Deployment-Nachweis.
- `/root/qdt-security-20261004/build-source-archive`: gesicherte Änderungen der
  entfernten Build-Container und Inventarmetadaten.
- `/root/qdt-security-20261004/packages`: Konfigurationssicherung, PostgreSQL-
  Dump, Paketstände und Upgrade-Protokoll.
- `/root/qdt-security-20261004/nats`: Sicherungen der ersten Hash-Umstellung.
- `/root/qdt-security-20261004/api`: vorherige Binaries und drei Zugangskonfigurationen,
  Auth-Datei, `rollback`, Prüfprotokolle und `VERIFIED` vom 16:53:55 UTC.

Der API-Rückfall muss gemeinsam für Binaries und Zugangskonfigurationen erfolgen.
Er würde den bisherigen Dienstzugang wiederherstellen und die letzte Härtung
teilweise zurücknehmen. Sicherungen enthalten weiterhin vertrauliche alte
Zugangsdaten; sie sind keine externe Recovery-Ablage. Aufbewahrung und sichere
Entfernung nach bestätigter Recovery gesondert festlegen.
