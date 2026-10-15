# RMM-Sicherheitsbestandsprüfung – 4. Oktober 2026

**Historischer Ausgangsbefund.** Die anschließend umgesetzten Änderungen und
verbleibenden Risiken stehen im [Umsetzungsbericht](SECURITY_HARDENING_2026-10-04.md).
Die folgenden Tabellen beschreiben ausdrücklich den Zustand vor der Härtung.

Geprüft: `142.132.165.65`, `rmm.q-dt.de` / `api.q-dt.de`, ca. 12:33–12:41 UTC.
Nur lesende Betriebssystem-/Datenbankabfragen, gezielte TCP-Verbindungsprüfungen
von außen und ein HTTP-HEAD-Aufruf. Keine Konfigurationsänderungen, Neustarts,
Schlüsselrotationen, Löschungen, Agentenbefehle oder Matrix-Testnachrichten.
Kennwörter, Schlüssel und Token wurden nicht ausgegeben.

## Priorisierte Befunde

| Priorität | Nachweis | Empfohlene Maßnahme |
|---|---|---|
| Hoch | UFW inaktiv; INPUT/FORWARD unter IPv4 und IPv6 grundsätzlich ACCEPT. Von außen erreichen zusätzliche Dienste die TCP-Verbindungsannahme. | Explizite Freigabeliste für Host und Docker; Verwaltungsdienste auf Loopback/VPN oder feste Monitoring-Quellen begrenzen. IPv6 mit berücksichtigen. |
| Hoch | TCP 8000 antwortet über unverschlüsseltes HTTP mit `401` und Basic-Auth-Challenge. Kein Dateizugriff ohne Anmeldung nachgewiesen. | Dienst nur hinter HTTPS-Reverse-Proxy oder VPN betreiben und direkten Port schließen. |
| Hoch | Beide aktiven Backup-Profile (IDs 1, 2) haben kein Recovery-Paket im RMM. | Recovery-Pakete einrichten und getrennt mit Kennwort aufbewahren; Wiederherstellung auf Ersatzsystem mit diesen Paketen abnehmen. Ob außerhalb des RMM bereits Schlüssel existieren, wurde nicht geprüft. |
| Hoch | 12 API-Schlüssel ohne Ablaufdatum; alle Eigentümer aktiv. Schlüssel IDs 6, 7, 9 besitzen über ihre Benutzerrolle Superuser-Rechte. | Verwendungszweck und letzte Nutzung ermitteln; je Integration eigene minimale Rolle und Rotation/Ablauf. Bestehende Integrationen dabei erhalten. |
| Hoch, Verfügbarkeit | `/` zu 97 % belegt, nur 4,6 GB frei. `/var/lib/docker` ca. 40 GB, `/var/lib/containerd` ca. 51 GB. | Kapazität schaffen; gestoppte Container und alte Images einzeln prüfen. Keine pauschale Volume-/Container-Löschung. |
| Mittel | 603 NATS-Kennworteinträge unverschlüsselt in der eingebundenen Auth-Datei; Dateimodus 0600. | Umstellung auf gehashte Verifier oder NKey nach Kompatibilitätstest; Provisioner einbeziehen. Nicht nur die generierte Datei ändern. |
| Mittel | Sieben aktive Dashboard-Benutzer; zwei Rollen-Superuser. Alle sieben haben außerdem Bulk-/Kommando-Rechte. | Prüfen, ob jeder Nutzer diese Rechte und seinen aktuellen Kundenumfang benötigt. |
| Mittel | Direkter Root-SSH-Zugang mit Schlüssel ist erlaubt. Passwort-/Keyboard-Interactive-Anmeldung deaktiviert. | Persönliche SSH-Konten mit sudo und Zugang über VPN/feste Quellen; getesteten Notfallzugang erhalten. |
| Mittel | Laut vorhandenen Paketlisten Updates für Caddy, Nginx, CrowdSec, PostgreSQL-Komponenten und Wazuh-Agent verfügbar. | Wartungsfenster und Paketprüfung; aus der Versionsdifferenz allein wurde keine konkrete CVE behauptet. Paketlisten wurden bei der Prüfung nicht aktualisiert. |
| Mittel | Update-Handler im ausgerollten Quellstand übermittelt URL/Version, aber keinen verpflichtenden Hash/Signaturnachweis. | Verbindliche Paketprüfung im Agenten und signiertes Manifest; Signierschlüssel außerhalb des RMM. |

## Erreichbarkeit und bestehender Schutz

TCP von außen erfolgreich: 22, 80, 443, 1024, 3000, 4430, 4433, 6556,
6888, 8000, 18018, 21115, 21116, 21117.

Zuordnung anhand laufender Prozesse:
- 3000: Grafana.
- 8000: gohttpserver, HTTP Basic Authentication.
- 6556: Checkmk-Agent-Controller.
- 6888/18018: `/opt/acronis/bin/updater`.
- 1024/4430/4433: Node/MeshCentral-Prozess.
- 21115–21117: veröffentlichte Docker-Ports für die vorhandene Fernwartung.

Ein offener Port beweist weder anonymen Zugriff noch eine ausnutzbare Schwachstelle.
Die benötigten Agent-/Mesh-/Fernwartungsports müssen vor Sperren zugeordnet werden.

PostgreSQL 5432, Redis 6379 und Go-API 18083 sind lokal gebunden und waren von
außen nicht erreichbar. Nginx 8080 und NATS 4222/9235 sind ebenfalls lokal gebunden.
Der externe NATS-WebSocket-Pfad läuft über den HTTPS-Proxy; der interne API-NATS-
Transport nutzt unverschlüsseltes NATS über Loopback. Dies ist kein Nachweis
unverschlüsselter Agent-Verbindungen über das Internet.

Weitere positive Befunde:
- 7/7 aktive Dashboard-Konten mit TOTP-Schlüssel; kein verknüpftes SSO.
  Einrichtung festgestellt, keine MFA-Anmeldung live durchgeführt.
- SSH: Passwortanmeldung aus, X11-Forwarding aus, maximal drei Authentifizierungsversuche.
- Wazuh-Agent, CrowdSec und Fail2ban aktiv. CrowdSec-Blocklist-Mirror registriert
  und in Caddy für RMM/API/Mesh eingebunden. Der inaktive Firewall-Bouncer bedeutet
  deshalb nicht, dass CrowdSec insgesamt wirkungslos ist.
- NATS-Konfiguration: 602 Nutzer dürfen ausschließlich ihre eigene Identität
  abonnieren; ein weiterer Dienstnutzer ist unbeschränkt. Keine aktive Prüfung
  fremder Publish-/Subscribe-Versuche vorgenommen.
- Go-API läuft als `tactical`, mit `NoNewPrivileges=yes`, `PrivateTmp=yes`,
  `ProtectSystem=full`, `ProtectHome=read-only`.
- API-Umgebungsdatei root:root/0600; Pilot-Recovery-Dateien 0600 in root/0700-
  Verzeichnissen. Pilotpakete ersetzen keine Recovery-Pakete der Produktivprofile.
- Redis für Login-Drosselung aktiv konfiguriert. Quellstand verwendet standardmäßig
  zehn Login-Versuche je Minute und 300 je Tag pro ermittelter Herkunft.
- S3-Standardziel im globalen Konfigurationsspeicher vorhanden und auf HTTPS
  konfiguriert. Keine benannten zusätzlichen S3-Ziele. Tatsächliche Object-Lock-
  Regeln, IAM-Rechte, Objektversionen und externe Schlüsselkopien nicht geprüft.
- Ein aktiver Matrix-Kanal mit HTTPS; 1117 Queue-Einträge als `sent` markiert,
  jüngster vom Prüftag. Keine anderen Queue-Zustände bei der Abfrage. Kein eigener
  Zustelltest und keine Prüfung, ob jedes gewünschte Sicherheitsereignis erfasst wird.
- 11.581 Audit-Einträge vorhanden; externer manipulationsgeschützter Export nicht
  nachgewiesen. Die Backup-Sicherheitsdokumentation nennt fehlende unabhängige
  Alarmierung für ausbleibende Sicherungen.

## Umsetzung in sinnvoller Reihenfolge

1. Freigabematrix für Admin/VPN, Monitoring, Mesh und Agenten erstellen; redundanten
   SSH-Zugang und zeitgesteuerten Rückfall vor Firewalländerungen vorbereiten.
2. Direkt erreichbare Zusatzdienste einschränken und Host-/Docker-Regeln gemeinsam
   umsetzen. Verbindungs- und Agent-Checks anschließend von außen wiederholen.
3. Kapazität nach Einzelprüfung erhöhen; Laufwerke und freie Kapazität alarmieren.
4. Recovery für Profile 1 und 2 abschließen; getrennten Speicher-/Löschschutz und
   Wiederherstellung auf Ersatzsystem verifizieren.
5. API-Schlüssel inventarisieren und schrittweise auf minimale Rollen/Rotation
   umstellen; phishingresistentes MFA und abgesicherte Massenaktionen ergänzen.
6. Paketpflege, Agent-Signaturprüfung, externe Audit-Protokolle und gezielte
   Matrix-Ereignisse mit Deduplizierung/Zustellüberwachung nachziehen.

Docker veröffentlicht Ports über eigene Regeln; UFW allein schützt diese nicht
zuverlässig. [Docker-Dokumentation](https://docs.docker.com/engine/network/packet-filtering-firewalls/).
NATS unterstützt alternative Zugangsnachweise wie NKey.
[NATS-Authentifizierung](https://docs.nats.io/learn/security/authentication-basics).

Grenzen: punktuelle Bestandsprüfung, kein vollständiger Penetrationstest,
keine IPv6-/UDP-Außenprüfung, keine Prüfung aller Kundengeräte und keine
Bestätigung der externen Backup-/Wazuh-Infrastruktur. Keine Kompromittierung
aus den Befunden abgeleitet.
