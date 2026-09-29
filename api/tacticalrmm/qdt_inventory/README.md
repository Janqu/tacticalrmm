# Inventory

The **Inventar** toolbar opens device records and customer-scoped model profiles.
Computers and SNMP devices may each be linked to one asset; unmonitored assets
(displays, phones, stock, etc.) may be entered manually. Import explicitly creates
records for all known agents/SNMP devices at one selected site. It does not scan,
poll or deploy anything. Repeated imports skip linked sources, and conflicting
inventory numbers are returned without overwriting any record.

## Device records

Records contain a globally unique inventory number, customer/site, category,
lifecycle state, manufacturer/model/serial, room/rack, assignee, supplier, purchase
date and price (EUR), warranty end, maintenance due date, notes, documentation URL
and up to 50 named text attributes. Lifecycle states cover planned, stock, active,
repair, retired and disposed. There is deliberately no delete endpoint: retirement
preserves the record and its history. Deleting an agent or SNMP device only removes
the technical link; the maintained asset remains. Sites/customers with inventory
records cannot be deleted until those records are reassigned.

Technical readings remain read-only and are fetched from the linked source;
discovery cannot overwrite maintained data. Imports copy the current name and
serial once. After a linked source is moved to a different site, reports omit
the outdated asset association. Users without access to both sites cannot read
the record through the old association. An administrator with both scopes can
update the asset site or unlink the source explicitly.

Profiles group customer-specific model information and shared text defaults.
Profile defaults are inherited live; per-device attributes override matching keys,
including an intentionally empty value. Editing a customer profile requires access
to all that customer's sites because the change can affect all assigned assets.
Profile manufacturer/model/documentation are copied by the UI only into empty
asset fields when assigning a profile. Changing a profile does not rewrite asset
master data. Profile notes are visible on the profile itself.

Each asset mutation records author, time and before/after values. This history
tracks maintained record fields, not telemetry or changes to inherited profile
defaults. Updates require `expected_version`; stale/missing versions return 409
and leave data unchanged. Profile updates use the same conflict check. Document
links reference existing documents; this feature does not upload files, store
passwords, send maintenance notifications or estimate depreciation.

## Permissions and API

Read: `can_list_sites` or `can_manage_sites`. Write: `can_manage_sites`.
Installer accounts are denied. All records, source choices, profiles, exports and
history are filtered to allowed customer/site scopes. Existing computer/printer
reports also include maintained data for matching linked device records under the
report's existing scope/permissions.

- `GET /qdt_inventory/options/`: accessible sites and choices.
- `GET /qdt_inventory/sources/?site={id}`: selectable sources, with linked asset IDs.
- `POST /qdt_inventory/import/` with `site`: create missing records, return counts/conflicts.
- `GET/POST /qdt_inventory/from-agent/{agent_id}/`: read the installed agent's asset
  or explicitly create it from the current name, site, device category and serial.
  Repeated POST requests return the existing record without another audit event.
  The **Geräteakte** action in the agent summary uses this flow and opens the record.
- `GET/POST /qdt_inventory/assets/`: paginated list/create.
- `GET/PUT/PATCH /qdt_inventory/assets/{id}/`: read/update.
- `GET /qdt_inventory/assets/{id}/history/`: paginated mutation history.
- `GET/POST /qdt_inventory/profiles/`: shared model profiles.
- `GET/PUT/PATCH /qdt_inventory/profiles/{id}/`: read/update profile.
- `GET /qdt_inventory/export/`: CSV of all matching maintained asset rows, with
  spreadsheet formula escaping. Filters match the asset list: `search`, `site`,
  `category`, `state`, `profile`. Exported model/serial fields are the maintained
  values, not inferred telemetry. Asset and history pages contain 50 rows.

## Installation and checks

Deploy backend/frontend together, run `python manage.py migrate qdt_inventory`,
then restart the backend. The migration depends on the existing local agent/SNMP
migrations; apply those as part of the same release. No production migration or
deployment is performed by the implementation work.

Run `python manage.py test qdt_inventory qdt_reports` using an isolated PostgreSQL
database. Tests exercise CRUD, validation, links, import idempotency, privacy,
profiles/default overrides, optimistic concurrency, immutable mutation history,
CSV escaping and report integration.

### Erweiterte Agentendaten

Die technische Erkennung einer einzelnen Geräteakte verwendet dieselbe
Feldaufbereitung wie der Rechnerinventarbericht: System, Domäne/Arbeitsgruppe,
IPv4/IPv6, MAC, DNS/DHCP, CPU-Kerne/Threads/Cache, BIOS/Mainboard/System-UUID,
RAM-Module, Grafiktreiber und Auflösung sowie Datenträger und Laufwerke.
Es werden nur explizit ausgewählte, bereits gemeldete Agentenfelder angezeigt;
fehlende Werte bleiben unbekannt. Kein zusätzlicher Scan oder Agent-Rollout.
Die Listenansicht liefert weiterhin nur die kompakte technische Zusammenfassung.

### Geräteansichten und verschlüsselte Anhänge

Die Geräteübersicht gliedert alle erkannten Felder nach System, Hardware,
Netzwerk und Speicher; neue/unbekannte Bereiche bleiben unter Weitere sichtbar.
Alle Daten ist eine vollständige durchsuchbare Ansicht. Der Gerätereport druckt
Stammdaten, Lebenszyklus, Zusatzfelder und technische Angaben unabhängig von
Filtern. Anhänge und Änderungsverlauf werden nicht in das PDF eingebettet.
Agent-Zusammenfassung und Agent-Aktionsmenü öffnen die Geräteakte; Agent öffnen
führt über die unveränderliche Agent-ID zurück zur Agentansicht.

Migration: `python manage.py migrate qdt_inventory` (0002_assetattachment).
Dateiinhalt UND Dateiname werden mit Fernet (cryptography) verschlüsselt in
PostgreSQL gespeichert. Dateigröße, Gerätezuordnung und Uploadzeit sind Metadaten.
Der Schlüssel wird aus `QDT_INVENTORY_ATTACHMENT_KEY_FILE` gelesen (Default:
`/etc/tacticalrmm/inventory-attachments.key`) und muss eine mit
`Fernet.generate_key()` erzeugte Datei sein, lesbar nur durch root/Dienstkonto.
Kein Rückfall auf SECRET_KEY oder Klartext bei fehlendem/falschem Schlüssel.
Schlüssel separat vom Datenbankbackup sichern; ein Verlust macht die Anhänge
unlesbar. Dies ist serverseitige Verschlüsselung, keine Ende-zu-Ende-Verschlüsselung.

Uploads bleiben bis zur Verschlüsselung im Arbeitsspeicher (10 MiB maximal,
50 Anhänge pro Gerät). Für den Attachment-Endpunkt muss der Reverse-Proxy
Request- und Response-Disk-Buffering abschalten (nginx: uwsgi_request_buffering off,
uwsgi_buffering off); TLS muss aktiv sein. Erlaubt: PDF, gängige Office-Formate,
Text/CSV und PNG/JPEG/WebP/GIF. Download immer als Attachment/octet-stream,
no-store, nosniff; keine öffentliche Medien-URL. Lesen/Schreiben verwendet dieselben
Standort- und Rollenrechte wie die Geräteakte. Hochladen und Löschen werden mit
Anhang-ID protokolliert, ohne Dateinamen oder Inhalte in der Historie abzulegen.
Größenlimit und zulässige Endung sind kein Virenscanner.

API: GET/POST `/qdt_inventory/assets/{id}/attachments/` (Multipart-Feld `file`),
GET/DELETE `/qdt_inventory/assets/{id}/attachments/{attachment_id}/`.


### Dienstrechte des Dokumentenspeichers

Bei `User=tactical` und `Group=www-data` fehlt den systemd-Prozessen die primäre
Benutzergruppe `tactical`. Für `rmm.service` und `daphne.service` ist daher ein
Drop-in mit `[Service]` / `SupplementaryGroups=tactical` erforderlich, wenn
Schlüsselverzeichnis und Schlüssel `root:tactical` mit 0750/0640 gehören.
Nach `systemctl daemon-reload` beide Dienste neu starten. Prüfung anhand von
`/proc/<MainPID>/status` und Upload/Download mit diesen tatsächlichen Gruppen;
ein einfacher `sudo -u tactical`-Test kann den Fehler verdecken.
Der Schlüssel bleibt unverändert. Die Anwendung protokolliert fehlende Leserechte,
ungültiges Schlüsselformat und nicht entschlüsselbare Anhänge getrennt, ohne
Schlüssel, Dateinamen oder Dateiinhalte zu protokollieren.
