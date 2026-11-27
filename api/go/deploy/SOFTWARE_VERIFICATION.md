# Softwareverteilung mit Installationsnachweis

Der bestehende Chocolatey-Katalog bleibt die Paketquelle. Im Installationsdialog
können bis zu 100 sichtbare Windows-Geräte ausgewählt werden. Die Oberfläche
sendet je Gerät einen bestehenden API-Auftrag und zeigt bestätigte und unklare
Anfragen getrennt. Stoppen/Schließen verhindert weitere Aufträge; bereits
übergebene Installationen laufen weiter. Der Installationsnachweis steht im
bestehenden Pending-Actions-Verlauf.

Die API erlaubt nur einzelne Paket-IDs, keine Kommandozeilenargumente oder lokalen
Manifest-/Paketdateien. Ein offener Auftrag für dasselbe Paket/Gerät verhindert
Doppelbeauftragung. Auftrag und Audit werden gemeinsam vor der Zustellung
persistiert. Unklare Zustellungen bleiben offen und werden nicht automatisch
wiederholt; vor manuellem Löschen muss der Gerätezustand geprüft werden.

Neue Windows-Agenten prüfen das exakte Paket vor und nach der Installation mit
`choco list --exact --limit-output`. Bei Chocolatey vor Version 2 wird zusätzlich
`--local-only` verwendet; Version 2 entfernte diesen Schalter:
https://docs.chocolatey.org/en-us/guides/upgrading-to-chocolatey-v2-v6/

Ein vorhandenes Paket wird nicht erzwungen neu installiert. Neue Installationen
laufen mit Bestätigung ohne Fortschrittsausgabe und maximal 20 Minuten. Agentinterne
Chocolatey-Installationen werden serialisiert. Erfolg erfordert eine lokale
Paketversion nach erfolgreicher Ausführung, nicht einen passenden Ausgabetext.

API, Oberfläche und Agent gemeinsam ausrollen. Ältere Agenten bleiben kompatibel,
ihre Textmeldungen sind ausdrücklich kein geprüfter Installationsnachweis.
Die Regel bestätigt Chocolateys Paketregistrierung, keinen Anwendungsstart oder
Dienstzustand. Eigene MSI-/Datei-/Registry-Erkennungsregeln und feste Zielversionen
sind damit noch nicht implementiert. Es wird keine Anwendung ungefragt deinstalliert
oder aktualisiert. Windows-Pilotprüfung und signierte Agent-Auslieferung stehen aus.
