# Named personal ticket views

Release `qdt-service-desk-20261030-named-views` adds up to 20 named filter
combinations per account/browser to the ticket overview. A saved view contains the
same nine validated fields as the last-view preference: site, status, priority,
channel, search, team, tag, sort and built-in ticket view. No ticket selection,
reply draft, credentials or message contents are stored. There is no server or
cross-device synchronisation.

The user chooses filters, enters a name and explicitly saves a new view. Choosing
an existing view immediately applies it on page one and remembers that active
filter combination. Current reply drafts and the selected ticket are retained.
Changed filters/names are labelled unsaved relative to the selected named view;
updating replaces it explicitly. Names are trimmed, limited to 60 characters and
unique ignoring case. Saved views remain when filters are reset.

Removal requires an inline confirmation and leaves current filters intact. The
last removed entry can be restored in that page session. Updates/removals reread
the current collection and check the selected entry revision, preserving edits on
a stale-tab conflict. Invalid/corrupt/full/blocked storage is reported and is not
silently overwritten. Entries are bounded, validated and rendered as plain text.

Applying a named view checks the current permitted sites. Explicit RMM-context
links disable named-view operations and offer the main ticket overview instead;
their site/device scope is preserved. The existing global last-view preference
continues to restore the active combination on reopening. A matching saved name
is selected when that combination is available.

Validation: 93 frontend tests, full frontend build/typecheck, dedicated build and
local browser create/switch/reload/update/rename/remove/restore/context checks.
Tests include account isolation, duplicate/invalid names, limits, stale revisions,
unreadable storage and inaccessible sites. Production acceptance changes only
browser preferences and creates no tickets or customer messages. The frontend-only
rollout preserves binaries, service PIDs, database, settings and documentation.

## Live-Abnahme

Release `qdt-service-desk-20261030-named-views` wurde aktiviert und mit `VERIFIED` abgeschlossen. Die angemeldete Live-Oberfläche bestätigte Speichern, Neuladen, Wechsel zwischen WhatsApp und allen Kanälen, Umbenennen/Aktualisieren sowie Löschen und Wiederherstellen. Temporäre Abnahmeansichten wurden entfernt; der vorherige WhatsApp-Filter blieb aktiv. Die Dokumentation wurde geöffnet, die Browserkonsole blieb fehlerfrei. Serverprogramme, Prozesse, Einstellungen und bestehende Frontenddateien wurden auf unveränderte Integrität geprüft.
