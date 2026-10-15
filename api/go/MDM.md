# Mobile Geräte für QDT-Kunden

## Implementierter Umfang

Das Modul verwaltet den Bestand firmeneigener Android-, iOS- und iPadOS-Geräte.
Der Android-Pilot unterstützt zusätzlich QR-Registrierung und manuellen
Statusabgleich über die Android Management API. Unter **Mobile Geräte** lassen sich
Geräte vormerken, bearbeiten, nach Kunde/Standort filtern und Vormerkungen
entfernen. Ein solcher Datensatz ist **keine Geräte-Registrierung**.

Ein Klick auf die Gerätebezeichnung öffnet die Detailansicht, auch mit Leserecht.
Sie trennt manuell erfasste Angaben von Google-Rückmeldungen und zeigt Registrierung,
Richtlinie, Codewiderruf und das paginierte Protokoll genau dieses Geräts. Hinweise
benennen ausstehende Schritte oder gemeldete Richtlinienabweichungen. Die Anzeige
zeigt gespeicherte Daten und keinen Live-Status; „Daten neu laden“ löst keinen
Anbieteraufruf aus. Der Google-Abgleich bleibt eine eigene Aktion in der Geräteliste.
Die vorhandenen Bestands-/Protokoll-APIs unterstützen dafür `?device=<ID>` zusätzlich
zu Kunde und Standort. Alle Filter begrenzen weiterhin den Rollenzugriff; Protokolle
entfernter Vormerkungen bleiben mit derselben Geräte-ID abrufbar.

- `can_view_mdm`: Bestand und Änderungsprotokoll der freigegebenen Standorte lesen.
- `can_manage_mdm`: zusätzlich Vormerkungen anlegen, bearbeiten und entfernen sowie Android
  registrieren und abgleichen. Enterprise-Verbindungen dürfen nur Superuser anlegen.
- Bestehende Rollen erhalten diese Rechte nicht automatisch; Superuser haben Zugriff.
- Kunden- und Standortfreigaben verwenden die vorhandene Rollenlogik. Eine Rolle
  ohne Kunden-/Standorteinschränkung ist wie bisher standortübergreifend berechtigt.
- Installer- und Agentenkonten sind ausgeschlossen.
- Plattform, Bezeichnung, Seriennummer, Modell und zugewiesene Person sind
  manuell erfasste Angaben, keine verifizierte Telemetrie.
- Der Status beginnt als `planned`, wechselt bei Registrierung zu `enrolling`
  und erst nach passender Google-Rückmeldung zu `managed`. Die API akzeptiert
  keine vom Benutzer gesetzten Verwaltungs- oder Compliancezustände.
- Google-Daten stehen getrennt von manuell erfassten Angaben: Modell, Seriennummer,
  Android-Version, angeforderter/angewendeter Gerätestatus, angewendete Richtlinie,
  Compliance und Zeitpunkt der letzten Gerätemeldung. Registrierung bedeutet
  weder Online-Status noch erfolgreich angewendete Richtlinie.
- Der Standort bleibt nach Erstellung fest. Eine falsch zugeordnete Vormerkung
  kann entfernt und neu angelegt werden, wenn beide Standorte freigegeben sind.
- Änderungen benötigen die aktuelle `version`; veraltete Schreib-/Löschversuche
  liefern HTTP 409. Jede Änderung und ihr Protokoll werden gemeinsam gespeichert.
- Das Protokoll ist standortgebunden und bleibt nach Entfernen einer Vormerkung
  erhalten. Es wird nicht in das bisherige, für agentenlose Einträge unbeschränkte
  Audit-Log geschrieben. Standorte mit MDM-Daten oder Protokollen sind gegen
  Löschung geschützt (HTTP 409).

## Installation und Prüfung

Migrationen `023_mdm.sql` und `024_mdm_android.sql` sowie `025_mdm_token_revocation.sql`
**vor dem Start der neuen API-Version** einspielen,
da sie auch zwei Spalten der Rollentabelle ergänzt. Frische Compose-Datenbanken
bekommen sie über `compose.yaml`. Für bestehende lokale Compose-Datenbanken:

```sh
go run ./api/go/cmd/upgrade-database/main.go
# Nach Datenbanksicherung: bestehendes Upgrade-Werkzeug mit --apply ausführen.
go run ./api/go/cmd/upgrade-database/main.go --apply
```

Vom Repository-Hauptverzeichnis ausführen. Das Werkzeug führt auch die
Migrationen 006–011, 027 und 028 aus;
023–025 sind unabhängig von den Backup-Migrationen 012–022. Es startet keine
Plattformanbindung und verändert keine Kundengeräte. Der Test verwendet eine
eigene Transaktion und ein temporäres Schema in der vorhandenen Testdatenbank:

```sh
cd api/go
TRMM_MDM_TEST_POSTGRES=1 go test ./internal/httpapi -run TestMDM -count=1
```

## Geführte Einrichtung in der Oberfläche

Unter **Mobile Geräte → Android einrichten** führt ein Assistent durch drei Schritte:

1. **Google-Zugang:** Ein Administrator wählt den originalen Servicekonto-JSON-Schlüssel
   (höchstens 64 KB). Die API prüft OAuth und einen lesenden Google-Projektzugriff,
   bevor sie die Datei mit Modus 0600 speichert. Der Zugang ist ohne Neustart nutzbar.
   Private Schlüssel, OAuth-Tokens und Dateipfade werden nie zurückgegeben. Bereits
   vorhandene Zugangsdaten werden nicht überschrieben; Schlüsselwechsel bleiben
   eine administrative Serveraufgabe. Der Browser entfernt die Dateiauswahl nach
   jedem Versuch und beim Schließen.
2. **Kunde verbinden:** Kunde, bestehendes Google-Unternehmen und vorhandene Richtlinie
   aus Listen auswählen. Beide Ressourcen werden vor dem Speichern erneut geprüft.
   Kundenwechsel verwirft die bisherige Auswahl; verspätete Antworten werden ignoriert.
3. **Erstes Gerät:** Android-Gerät am Kundenstandort vormerken, anschließend den
   Registrierungs-QR-Code öffnen. Einzige Kundenstandorte werden vorgewählt.

Serverseitig wird dafür einmalig `QDT_MDM_SETTINGS_DIR` auf ein dauerhaftes,
für den API-Benutzer beschreibbares Verzeichnis mit Modus 0700 gesetzt. Dort liegt
anschließend `android.json`. Keine Ablage unter dem Webroot. Die Datei gehört in
verschlüsselte administrative Sicherungen, niemals ins Repository. Ohne diese
Option bleibt der Upload deaktiviert; bestehende Konfiguration über
`QDT_ANDROID_CREDENTIALS_FILE` funktioniert weiterhin. Beide Quellen dürfen nicht
unterschiedliche gespeicherte Schlüssel enthalten. Beim Start werden Symlinks,
zu offene Rechte und ungültige Schlüssel abgelehnt.

Die neuen Endpunkte `/mdm/android/setup/`, `/mdm/android/enterprises/` und
`/mdm/android/policies/` erfordern Dashboard-Token, MDM-Verwaltungsrecht und
Superuserstatus. Ein erfolgreicher erster Upload wird ohne Geheimnisse im
Serverjournal protokolliert. Google-Auswahllisten sind auf 10.000 Einträge und das
bestehende Anfragezeitlimit begrenzt; Anbieterfehler liefern keine Teilbestände.
Die Listenantworten enthalten nur Namen und Bezeichnungen, keine Richtlinieninhalte.

Google-Projektfreigabe, Servicekonto sowie Unternehmen/Richtlinien müssen weiterhin
bei Google vorbereitet werden. Der Assistent legt sie nicht automatisch an.
[Google-Servicekonto vorbereiten](https://developers.google.com/android/management/service-account).
Apple wird ausdrücklich als reine Bestandserfassung dargestellt; Zertifikate können
noch nicht hochgeladen werden, solange die Apple-MDM-Anbindung fehlt.

## Android-Pilot einrichten

Voraussetzung ist ein Google-Cloud-Projekt mit Android Management API, passender
Service-Account-Berechtigung und freigegebenem Geräte-Kontingent. QDT benötigt
für das kommerzielle Angebot die entsprechende Google-Freigabe. Die Google-
Registrierung der Kundenorganisation und das Erstellen der Enterprise/Richtlinie
sind noch nicht in die Oberfläche integriert. Es werden bestehende Ressourcen
im eigenen freigegebenen Google-Projekt verwendet.

1. Service-Account-JSON außerhalb des Repositorys auf dem Server hinterlegen.
   Die Datei muss für den API-Prozess lesbar sein, darf aber nicht öffentlich
   bereitgestellt werden. Keine Zugangsdaten in Gerätefelder oder Chat kopieren.
2. `QDT_ANDROID_CREDENTIALS_FILE` auf den Dateipfad im API-Prozess setzen. Ohne
   Einstellung bleibt die Anbindung deaktiviert; ein gesetzter, aber ungültiger
   oder fehlender Dateipfad verhindert den API-Start. OAuth- und API-Adressen sind
   fest auf Google begrenzt; HTTP-Weiterleitungen werden nicht verfolgt.
3. Für Compose kann nach Datenbankupgrade das optionale Overlay verwendet werden:

   ```sh
   export QDT_ANDROID_CREDENTIALS_SOURCE=/absolute/server/path/android-service-account.json
   docker compose -p qdt-rmm -f compose.yaml -f docker/qdt-rmm/compose.mdm.yaml up -d --build api web
   ```

   Das Overlay bindet die Datei ausschließlich in die API und schreibgeschützt
   ein. Die Datei muss auch für den Containerbenutzer lesbar sein. Für spätere
   Compose-Aufrufe beide Dateien verwenden. Bestehende weitere Overlays ebenfalls
   beibehalten. Dieser Befehl ist eine Betriebsanleitung, kein bereits erfolgtes Deployment.
4. Als Superuser unter **Mobile Geräte → Android einrichten** den Kunden,
   das Google-Unternehmen und die Richtlinie aus den geladenen Listen auswählen.
   Beide Ressourcen werden bei Google geprüft. Die Zuordnung ist eindeutig und
   unveränderlich: Eine Enterprise gehört genau einem Kunden. Ersteller und
   Prüfzeitpunkt bleiben in der Verbindung gespeichert.
5. Android-Gerät am richtigen Standort vormerken. Eine eingetragene Seriennummer
   muss später exakt zur Google-Rückmeldung passen. **Registrieren** erzeugt einen
   einmal nutzbaren Code mit einer Stunde Laufzeit und der verbundenen Richtlinie.
   Der Pilot verwendet `PERSONAL_USAGE_DISALLOWED` für firmeneigene Arbeitsgeräte;
   BYOD und dedizierte Geräte ohne Benutzer sind nicht Teil dieses Ablaufs.
6. Auf einem neuen oder bereits zurückgesetzten Testgerät im Begrüßungsbildschirm
   sechsmal dieselbe Stelle antippen, QR-Code scannen und Einrichtung abschließen.
   Die konfigurierte Richtlinie wird dabei angewendet. Gegebenenfalls verlangt
   Google die Anmeldung mit dem Unternehmenskonto. Der Code wird lokal im Browser
   gezeichnet, weder an einen QR-Dienst geschickt noch im Änderungsprotokoll gespeichert.
7. **Status abgleichen** liest den Google-Bestand. Übernahme nur bei passender
   Enterprise, Registrierungskennung, Firmenbesitz, vollständig verwaltetem Modus
   und gegebenenfalls Seriennummer. Mehrdeutige Treffer werden abgelehnt.

Ein bereits ausgestellter, noch gültiger Code lässt sich erneut anzeigen. Bei
einem eindeutig abgelehnten Erstellungsauftrag wird die Vormerkung freigegeben.
Bei Timeout/unklarem Ergebnis wird **kein zweiter Code automatisch erzeugt**:
Google liefert beim Token-GET/List keine `additionalData`, daher kann eine
verlorene Erstellungsantwort nicht zuverlässig aus der Tokenliste rekonstruiert
werden. Zuerst Gerätestatus abgleichen; falls keine Registrierung vorliegt, ist
eine administrative Prüfung beim Anbieter nötig. Auch abgelaufene, unbenutzte
Codes werden derzeit nicht erneuert. Kein manuelles Zurücksetzen auf `planned`,
solange eine Registrierung beim Anbieter noch möglich oder ungeklärt ist.

### Registrierungscode widerrufen

**Code widerrufen** macht einen bekannten, ausstehenden Android-Code bei Google
ungültig. Die Oberfläche erklärt die Wirkung vor der Bestätigung. Erforderlich
sind Verwaltungsrecht, Standortzugriff und die aktuelle Geräteversion. Bei
unbekanntem Token (verlorene Erstellungsantwort) bleibt die Aktion gesperrt.

Der Widerruf wird zuerst dauerhaft vorgemerkt und protokolliert; ab diesem Zeitpunkt
liefert die API keinen QR-Code mehr. Erst eine bestätigte Löschung oder HTTP 404
für den bekannten Token markiert den Widerruf als abgeschlossen. Timeout, HTTP 202
oder andere Fehler bleiben unbestätigt. **Widerruf erneut prüfen** wiederholt nur
die idempotente Tokenlöschung, erzeugt keine Registrierung und keinen Geräteauftrag.
Ein bereits bestätigter Widerruf erzeugt keinen weiteren Anbieteraufruf/Audit-Eintrag.

Google beschreibt den Widerruf als Sperre gegen zukünftige Tokenverwendung.
Bereits gestartete Einrichtungen können nachlaufen. Deshalb bleiben Kennung,
Tokenreferenz und Geräteeintrag erhalten; der Statusabgleich nimmt passende späte
Rückmeldungen weiterhin an. Es wird kein Gerät gelöscht oder zurückgesetzt.
[Google: Tokenwiderruf](https://developers.google.com/android/management/reference/rest/v1/enterprises.enrollmentTokens/delete)

`enrolling`/`managed`-Einträge können nicht über die Vormerkungsmaske verändert
oder gelöscht werden. Automatische Codeerneuerung und Wiederregistrierung bleiben
gesperrt: Ein leerer momentaner Google-Bestand beweist nicht, dass keine Einrichtung
mehr läuft.
Der erste Abgleich durchsucht höchstens 100 Seiten zu je 100 Geräten innerhalb
von 30 Sekunden; danach wird die bekannte Google-Geräte-ID direkt gelesen.
Für große Flotten und automatischen Betrieb folgen Pub/Sub und Hintergrundabgleich.

## Verifikation und verbleibender Ausbau

Die Tests verwenden eine isolierte PostgreSQL-Datenbank und einen lokalen
HTTPS-Server als Google-Ersatz. Sie prüfen Kundentrennung, Rollen, Tokenbindung,
partielle Token-GET-Antworten, Pagination, doppelte Treffer, unklare Antworten,
Audit und Migrationen. Zusätzlich prüfen sie Widerrufsfehler, explizite
Wiederholung, Audit-Rollback und späte Gerätemeldungen nach Codewiderruf. Noch kein End-to-End-Nachweis mit Google-Zugang und Hardware.

Noch offen: Google-Kunden-Onboarding, Richtlinieneditor, App-Verteilung,
Erneuerung der Registrierung, automatischer Statusabgleich, Geräteaufträge
(Sperren/Wipe), BYOD und Fernunterstützung. Apple bleibt vorerst beim Gerätebestand.
Für den Apple-Piloten werden MDM-CSR-Signierung, MDM-Push-Zertifikat, HTTPS,
Gerätezertifikate/SCEP und ein MDM-Dienst benötigt; danach folgen Apple Business
Manager/ADE, Profile, Apps und Zertifikatserneuerung.

Primärquellen für Einrichtung und Plattformgrenzen:
- [Android-Registrierung und QR-Code](https://developers.google.com/android/management/provision-device)
- [Partielle Token-GET-Antwort](https://developers.google.com/android/management/reference/rest/v1/enterprises.enrollmentTokens/get)
- [Google: zulässige Nutzung](https://developers.google.com/android/management/permissible-usage)
- [Google: Produktionsfreigabe](https://developers.google.com/android/work/release-solution)
- [Apple: MDM-CSR-Signierung](https://developer.apple.com/help/account/certificates/mdm-vendor-csr-signing-certificate)
- [NanoMDM und separat benötigte Komponenten](https://github.com/micromdm/nanomdm)
