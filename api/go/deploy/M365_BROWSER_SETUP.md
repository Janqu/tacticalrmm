# Microsoft 365: Einrichtung per Browser-Anmeldung

Der Assistent „Anwendung automatisch registrieren“ im Service Desk nutzt keine
Gerätecode-Anmeldung und keine Azure CLI mehr. Der Administrator des Kunden meldet
sich normal im Browser bei Microsoft an (OAuth Authorization Code + PKCE) und
erteilt dabei einmalig die Zustimmung für die QDT-eigene, mandantenübergreifende
Einrichtungsanwendung. Das RMM legt danach im Kundenmandanten die eigentliche
Mail-Anwendung an.

## Ablauf

1. Technikeroberfläche: Supportpostfach (optional Mandant) eingeben,
   „Bei Microsoft anmelden“. Der Browser wechselt im selben Tab zu Microsoft.
2. Microsoft zeigt Anmeldung und Zustimmung für die Einrichtungsanwendung.
3. Rückleitung an `<AGENT_API_URL>/service_desk/microsoft/setup/callback/`.
   State (einmalig, 10 Minuten gültig) bindet die Rückkehr an die Einrichtung des
   startenden RMM-Benutzers und an die Einstellungsversion; der PKCE-Verifier bleibt
   auf dem Server.
4. Der Server tauscht den Code gegen ein Token und legt mit diesem Token an:
   Anwendung „QDT RMM Service Desk“ (nur eigener Mandant, Mail.Read und Mail.Send
   als Anwendungsberechtigungen), Client-Secret (6 Monate), Dienstprinzipal, und
   erteilt Mail.Read und Mail.Send per `appRoleAssignedTo` (entspricht der
   Administratorzustimmung). Existiert die Anwendung bereits, bricht er ab.
5. Postfachzugriff wird automatisch (etwa eine Minute) und danach auf Anforderung
   geprüft. Bei Erfolg: Speicherung wie bisher (Anbieter `microsoft`, App-only),
   **Maildienst bleibt deaktiviert**. Bei Fehler oder Abbruch wird die gerade
   angelegte Anwendung wieder gelöscht.

Das Token der Einrichtungsanmeldung liegt nur im Arbeitsspeicher der laufenden
Einrichtung (höchstens 10 Minuten) und wird nie gespeichert, protokolliert oder an
den Browser gegeben. Es gibt kein Refresh-Token (`offline_access` wird nicht
angefordert).

## Berechtigungen der Einrichtungsanwendung (delegiert, Microsoft Graph)

| Berechtigung | Zweck |
| --- | --- |
| `openid` | Mandanten-ID des angemeldeten Administrators (ID-Token) |
| `Application.ReadWrite.All` | Anwendung anlegen, Secret hinzufügen, Dienstprinzipal anlegen, Microsoft Graph nachschlagen |
| `AppRoleAssignment.ReadWrite.All` | Mail.Read und Mail.Send erteilen |

`AppRegistration.Create` würde nur das Anlegen abdecken; Secret und Dienstprinzipal
benötigen delegiert `Application.ReadWrite.All`. Beide Graph-Berechtigungen
erfordern Administratorzustimmung.

## Benötigte Entra-Rolle des angemeldeten Administrators

- Empfohlen: **Globaler Administrator**.
- Minimal: **Administrator für privilegierte Rollen** (laut Microsoft die einzige
  eingeschränkte Rolle, die Microsoft-Graph-App-Rollen zuweisen darf) und zusätzlich
  **Anwendungsadministrator** oder **Cloudanwendungsadministrator**, falls normale
  Benutzer im Mandanten keine Anwendungen registrieren dürfen.
- Die Zustimmung zur Einrichtungsanwendung selbst (nur delegierte Rechte) kann ein
  Globaler Administrator, Administrator für privilegierte Rollen oder
  Cloudanwendungs-/Anwendungsadministrator erteilen.

Quellen: Microsoft Graph „Grant an appRoleAssignment for a service principal“,
„Create application“, Entra „Grant tenant-wide admin consent“.

## Einmalige Einrichtung der QDT-Einrichtungsanwendung (im QDT-Mandanten)

1. https://entra.microsoft.com → Entra ID → App-Registrierungen → Neue Registrierung.
2. Name: `QDT RMM Microsoft 365 Einrichtung`.
   Unterstützte Kontotypen: **Konten in einem beliebigen Organisationsverzeichnis
   (mehrinstanzenfähig)**.
3. Umleitungs-URI: Plattform **Web**,
   `https://api.q-dt.de/service_desk/microsoft/setup/callback/`
   (immer `AGENT_API_URL` des Service-Desk-Dienstes + Pfad; `/service_desk/` wird nur
   auf api.q-dt.de an den Dienst geleitet, deshalb nicht rmm.q-dt.de).
4. API-Berechtigungen → Berechtigung hinzufügen → Microsoft Graph →
   **Delegierte Berechtigungen**: `openid`, `Application.ReadWrite.All`,
   `AppRoleAssignment.ReadWrite.All`. Keine Anwendungsberechtigungen.
   Im QDT-Mandanten ist keine Administratorzustimmung nötig; sie erfolgt je Kunde
   bei der Anmeldung.
5. Zertifikate & Geheimnisse → Neuer geheimer Clientschlüssel (z. B. 12 Monate).
   Wert sofort kopieren; Ablaufdatum notieren und rechtzeitig erneuern.
6. Übersicht: „Anwendungs-ID (Client)“ notieren.
7. Optional: Branding/Herausgeberüberprüfung, damit Kunden einen verifizierten
   Herausgeber sehen.

## Server-Konfiguration

Variablen für `rmm-service-desk.service`:

```
QDT_M365_SETUP_CLIENT_ID=<Anwendungs-ID>
QDT_M365_SETUP_CLIENT_SECRET=<geheimer Wert>
```

Vorschlag: eigene Datei `/etc/rmm-service-desk-m365-setup.env`, Besitzer `root`,
Modus `0600`, per Drop-in eingebunden:

```
# /etc/systemd/system/rmm-service-desk.service.d/m365-setup.conf
[Service]
EnvironmentFile=/etc/rmm-service-desk-m365-setup.env
```

Danach `systemctl daemon-reload && systemctl restart rmm-service-desk`. Das Secret
nicht in Repository, Shell-Verlauf oder Tickets ablegen. Außerdem müssen wie bisher
`AGENT_API_URL` (HTTPS) und `CORS_ALLOWED_ORIGINS` gesetzt sein.

Fehlt eine Variable, meldet der Assistent „nicht konfiguriert“; die manuelle
Anbindung und „Microsoft 365 (Anmeldung im Browser)“ funktionieren weiter.
Azure CLI wird auf dem Server nicht mehr benötigt.

## Fehlermeldungen

Zustimmung abgelehnt (AADSTS65001/65004, `access_denied`), Administratorzustimmung
nötig (AADSTS90094), Richtlinie/bedingter Zugriff (AADSTS53xxx, 50105), fremder
Mandant (AADSTS50020), Einrichtungsanwendung nicht mehrinstanzenfähig
(AADSTS700016), fehlende Rolle (Graph 401/403 beim Anlegen bzw. beim Erteilen),
Anwendung existiert bereits. Nur der AADSTS-Code wird angezeigt.

## Grenzen

- Nicht gegen einen echten Mandanten getestet; Microsoft wurde in Tests durch
  lokale Fakes ersetzt.
- Einrichtungen sind prozesslokal; nach einem Neustart neu starten und ggf.
  unvollständige Anwendungen im Mandanten prüfen.
- Mail.Read/Mail.Send gelten zunächst mandantenweit; vor der Aktivierung in
  Exchange auf die vorgesehenen Postfächer begrenzen.
- Eine vorhandene Anwendung „QDT RMM Service Desk“ blockiert eine neue
  Einrichtung (z. B. zur Secret-Erneuerung): alte Anwendung löschen oder Secret
  manuell erneuern.
