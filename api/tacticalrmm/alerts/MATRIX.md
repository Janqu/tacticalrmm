# Matrix-Alarmkanäle

Konfiguration: Einstellungen → Matrix-Kanäle. Pro Kanal Homeserver (HTTPS-Origin), Raum-ID, Name eines globalen Bot-Token-Schlüssels, Aktivierung, Schweregrade und Entwarnungen festlegen. Der tatsächliche Token wird nur im globalen Schlüsselspeicher hinterlegt und nicht über die Kanal-API zurückgegeben.

Erstellen, Bearbeiten und Testversand benötigen `can_edit_core_settings` und zusätzlich `can_view_global_keystore`: Zieländerungen und Tests können den ausgewählten Schlüssel offenlegen. Lesen benötigt weiterhin `can_view_core_settings`. Bereits eingerichtete Kanäle und automatische Zustellungen bleiben unverändert.

Auswahl: Alarmvorlage → General Settings → Matrix-Alarmkanäle; SNMP-Gerät → Matrix-Alarmkanäle. Mehrere Kanäle sind möglich, unabhängig von E-Mail, SMS und Script-/Webhook-Aktionen. Alarmvorlagen gelten für Agent-Ausfälle, Checks und Tasks. SNMP-Geräte wählen ihre Kanäle separat. Reports sind hier nicht angeschlossen.

Der Bot muss Mitglied des Raums sein. Nur unverschlüsselte Räume werden direkt unterstützt; verschlüsselte oder nicht prüfbare Räume werden blockiert, niemals auf Klartext umgestellt. Testnachrichten werden nur nach Klick auf „Testnachricht senden“ ausgelöst, auch bei deaktivierten Kanälen.

Zustellungen werden pro Alert, Kanal und Ereignis gespeichert. Wiederholungen verwenden dieselbe Matrix-Transaktions-ID. Drei Celery-Wiederholungen erfolgen nach Fehlern; der Versandstatus zeigt den letzten Fehler. Ausstehende Zustellungen ohne Fehler werden durch Celery Beat erneut eingereiht. Entwarnungen werden nur für zuvor eingereihte Alarme und erst nach deren erfolgreichem Versand gesendet. Periodische Alarm-Erinnerungen sind nicht Teil dieses Kanals.

## Prüfung und Rollout

- Frontend-Produktionsbuild und Lint bestanden.
- Transporttests (URL-Prüfung, JSON, Verschlüsselungssperre) lokal bestanden.
- Django-Regressionstests: `python manage.py test alerts.test_matrix` mit separater Testdatenbank ausführen. Die sechs Matrix-Tests haben im isolierten PostgreSQL-Testbereich bestanden.
- Vor Rollout: `python manage.py makemigrations --check --dry-run alerts qdt_snmp` und Django-Tests ausführen.
- Migrationen: alerts/0015_matrix_channels und qdt_snmp/0004_matrix_channels.
- Backend und Frontend zusammen ausrollen; Django/Celery-Worker/Celery-Beat anschließend neu starten.
- Raum und Bot-Token müssen nach dem Rollout konfiguriert und der Kanal zugeordnet werden. Es wurde keine reale Chatnachricht versendet.
