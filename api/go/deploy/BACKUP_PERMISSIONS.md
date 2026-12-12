# Getrennte Restore-Berechtigung

Vor dem neuen Go-API-Binary `backup-restore-permission.sql` auf der RMM-Datenbank
anwenden. Bei erstmaliger Migration übernimmt `can_restore_backups` den bisherigen
Wert von `can_manage_sites`. Erneutes Anwenden überschreibt keine später entzogenen
Rechte. Neue Rollen erhalten das Recht nicht automatisch. Im Rollenformular kann
es anschließend unabhängig von Standortverwaltung vergeben werden.

Das Recht schützt Restore, Prüfung, Lesen gesicherter Dateien, Abbruch,
Recovery-Agent-Auswahl und Schlüsselverwaltung. Kunden-/Standortgrenzen bleiben
zusätzlich wirksam. Fernzugriff (`can_use_mesh`, die allgemeine Fernzugriffs-Berechtigung), Skripte (`can_run_scripts`) und
Agent-Updates (`can_update_agents`) behalten ihre bestehenden getrennten Rechte.
Für die Navigation sind gegebenenfalls die bisherigen Leserechte nötig.

API und Rollenformular gemeinsam ausliefern. Die Python-API darf diese Routen
nicht parallel bedienen: sie kennt das neue Recht nicht. Das Go-Schema für
Neuinstallationen enthält das Feld; die bestehende Datenbank benötigt die Migration.

Restore-/Schlüssel-POSTs schreiben vor Ausführung einen Audit-Eintrag und danach
das HTTP-Ergebnis mit Benutzer, Route, Objekt-ID und angefordertem sowie, sofern
aufgelöst, tatsächlichem Zielgerät. Anfrage-/Antwortkörper, Kennwörter,
Schlüsselpakete und Dateiinhalte werden nicht protokolliert. Ohne initialen
Audit-Eintrag wird der Auftrag nicht ausgeführt. Ein erfolgreicher HTTP-Auftrag
beweist keinen abgeschlossenen Restore; dessen Laufstatus steht separat im
Restore-Verlauf. Scheitert das abschließende Audit, bleibt der Anfrage-Eintrag
bestehen und die API fordert zur Statusprüfung vor erneutem Versuch auf.
