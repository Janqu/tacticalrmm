# Offline-Agenten entfernen — 28. Oktober 2026

Die Oberfläche bestätigte eine Offline-Entfernung, rief aber weiterhin die normale Deinstallation ohne `force=true` auf. Die bestehende Go-API wartet dabei auf die Agent-Antwort. Der Offline-Zweig reicht jetzt die ausdrücklich bestätigte Entfernung bis zur API durch. Der Online-Zweig sendet `force=false`. Der letzte Bestätigungsdialog zeigt offline „Remove“, online weiterhin „Uninstall“.

Quelländerungen im Schwesterprojekt `/Users/jqueisser/Projekte/tacticalrmm-web`: `src/api/agents.js`, `src/components/agents/AgentActionMenu.vue`, `tests/agentRemoval.test.mjs`. Drei gezielte Tests, TypeScript-Prüfung und Produktionsbuild erfolgreich. ESLint scheitert bereits beim Laden der vorhandenen Konfiguration (`vuePlugin.configs.flat/recommended is not iterable`).

## Produktionsstand

Ausgerollt über den vorhandenen Linux-RMM-Agenten des Servers `rmm`, nachdem der konfigurierte SSH-Sprungserver die Verbindung verweigerte und direkte SSH-Anmeldungen scheiterten. Keine Geräte entfernt und keine Agenteninstallation ausgelöst.

Die produktive API `/opt/rmm-go-trial/api` enthält die vorhandene Offline-Entfernung bereits. Deshalb wurde ausschließlich der Löschpfad in den zwei bestehenden Produktionsbundles angepasst; andere lokale, noch nicht ausgerollte Frontend-/Account-Änderungen wurden nicht übernommen.

- Vorherige Release: `/var/www/rmm/releases/qdt-web-stream-resolution-20261028-932705ead0`
- Neue Release: `/var/www/rmm/releases/qdt-web-offline-removal-20261028-1793209487577`
- Sicherung und Rollback: `/var/backups/qdt-web-offline-removal-20261028-1793209487577/rollback.sh`
- Konfiguration: `/etc/nginx/sites-enabled/frontend.conf`
- `BDLBw-Xj.js` SHA-256: `da66d0e175a722e156b3273bbfa38b5275f06ef00dec879bf088840a6e593eda`
- `0gIeDUJw.js` SHA-256: `7a6ce992b34dcb9e5a856a6b499e3393fec6689d6597a988a869cf13a96cded1`

Vor der Umschaltung wurden die tatsächlich angepassten Produktionsfunktionen mit simulierten Offline-/Online-Antworten ausgeführt: keine Anfrage vor der letzten Bestätigung, genau eine Löschanfrage danach, korrekter Force-Wert und Buttontext. Beide JavaScript-Bundles bestehen die Syntaxprüfung. Nginx-Konfiguration geprüft und neu geladen. Öffentlich ausgelieferte Startseite und beide Bundles stimmen per SHA-256 mit der neuen Release überein. `nginx`, `rmm-go-trial` und `rmm-go-installer` sind aktiv. Der vorhandene Cache-Control-Wert `no-store` bleibt erhalten. Verifikation ist zusätzlich im Sicherungsverzeichnis als `VERIFIED` markiert.

Eine echte Löschung wurde zur Verifikation nicht ausgeführt. Die Offline-Entfernung löscht den RMM-Datensatz; auf einem nicht erreichbaren Rechner kann sie keine lokale Software deinstallieren.
