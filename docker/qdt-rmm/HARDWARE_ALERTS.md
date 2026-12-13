# Hardware-Prüfungen und Matrix-Alarme

Implementiert, noch nicht produktiv ausgerollt (2026-10-03).

Unter Geräte → Prüfungen und in Überwachungsrichtlinien steht „Hardware“ zur
Verfügung. Je Gerät bzw. Richtlinie ist eine Prüfung pro Hardware-Art möglich.

| Prüfung | Erkennung / Voraussetzung |
| --- | --- |
| SMART / NVMe | Gesamtzustand, ausstehende/nicht korrigierbare Sektoren, wiederzugewiesene Sektoren, NVMe-Warnbits, Medienfehler und Verschleiß; `smartctl` erforderlich |
| Temperaturen | Vom Betriebssystem erreichbare Sensoren; Warn-/Fehlergrenzen und Hysterese einstellbar |
| Arbeitsspeicher | Belegung anhand des verfügbaren RAM; Grenzen einstellbar |
| Dateisysteme | Belegung lokaler eingebundener Dateisysteme; Grenzen einstellbar |
| Inodes | Belegung verfügbarer Inodes; Grenzen einstellbar |
| ZFS | `zpool`: Poolzustand und Belegung; 80 % Warnung, 95 % Fehler |
| Linux Software-RAID | md-Arrayzustand, fehlende Mitglieder und laufende Wiederherstellung aus sysfs |
| ECC | Linux-EDAC: korrigierte Fehler als Warnung, nicht korrigierbare Fehler kritisch; kumulativ seit Systemstart |

Nicht erreichbare Sensoren, fehlende Werkzeuge, unvollständige Abfragen und
verschwundene zuvor bekannte Sensoren werden nicht als gesund bewertet.
SMART-Abfragen starten keine Selbsttests und überspringen schlafende Laufwerke.
SMART benötigt unter Windows ggf. smartmontools unter Program Files. Virtuelle
Datenträger, USB-Bridges und Hardware-RAID-Controller können Werte verbergen.
Lüfter, Netzteile, IPMI/iDRAC und herstellerspezifische RAID-Controller sind nicht
Teil dieser Erweiterung. SMART ersetzt keine getestete Datensicherung.

## Alarmierung

Vorhandene Matrix-Kanäle am Gerät oder in der Alarmvorlage verwenden und dort
Warnungen, Fehler sowie Entwarnungen einschalten. Der Alarm enthält Rechner,
Hardware-Art und konkrete Messwerte. Die eingestellte Zahl aufeinanderfolgender
Fehlmessungen gilt vor dem ersten Alarm. Ein unveränderter Zustand erzeugt keine
neue Meldung; eine Verschlechterung eskaliert. Entwarnung erfolgt erst nach der
eingestellten Zahl gesunder Messungen und unterhalb der Hysteresegrenze.
Wartungsmodus, bestehende Rechte und Zustellwarteschlange bleiben maßgeblich.

Der Server validiert Typ, Grenzen, Umfang und Zeitstempel der Messungen.
Wiederholte identische Zeitstempel werden abgelehnt. Veraltete bzw. unplausible
Messungen zählen nicht als gesund. Änderungen an der Hardware-Konfiguration
verwerfen bisherige Sensornachweise; offene Alarme bleiben bis zur erneuten
Bewertung bestehen. Bei absichtlich entfernten Sensoren die Konfiguration ändern
oder die Prüfung neu anlegen; unverändertes Speichern setzt die Nachweise nicht zurück.

Die Oberfläche markiert ausbleibende Messungen als überfällig. Diese Anzeige ist
noch kein eigener serverseitiger Matrix-Wächter für einen hängenden Check bei
weiterhin erreichbarem Agenten. Vorhandene Geräte-Offline-Alarme bleiben aktiv.

## Rollout

1. Aktuellen Datenbankstand sichern; Migration `028_hardware_checks.sql` anwenden.
2. Passendes Go-Backend und Frontend gemeinsam veröffentlichen. Die Implementierung
   liegt unter `api/go`. Die frühere Kopie `output/qdt-rmm-go` ist veraltet und
   nicht mehr eingebunden; gebaut und ausgerollt wird nur `api/go`.
3. Den aktualisierten Go-Agenten zunächst auf einem Testgerät je Plattform
   installieren. Erst danach Hardware-Prüfungen zuweisen: alte Agenten führen
   diesen Prüfungstyp nicht aus.
4. Messwerte mit dem tatsächlichen Gerät vergleichen; Grenzwerte passend zu
   Hersteller und Einsatz wählen. Fehlendes Werkzeug, Warnung, Fehler und
   Entwarnung prüfen; Matrix-Zustellung im vorgesehenen Raum bestätigen.
5. Erst nach erfolgreicher Geräteabnahme auf weitere Kunden ausweiten.

Automatisierte Tests decken Parser, ungültige/fehlende Sensorwerte, Hysterese,
Entwarnung, Zugriffsrechte, Wartungsmodus und die Matrix-Zustellung gegen einen
lokalen TLS-Testserver ab. Dabei werden keine echten Matrix-Nachrichten gesendet.
Reale Sensoren und produktive Matrix-Räume sind damit noch nicht abgenommen.

SMART-Referenz: [smartctl-Handbuch](https://manpages.debian.org/testing/smartmontools/smartctl.8.en.html).
