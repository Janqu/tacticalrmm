# Gerätesignaturen für MCP-Freigaben

1. Rollout von API, Webansicht und iPhone-App vorbereiten. Die bisherigen Freigaben bleiben verfügbar, solange die Gerätepflicht deaktiviert ist und der Dienst keinen Geräteschlüssel gespeichert hat.
2. Einen einmaligen Freischaltcode aus 32 kryptografisch zufälligen Bytes erzeugen, als Base64url ohne Padding kodieren und außerhalb des RMM-Kontos an den Geräteinhaber übergeben. Nur den hexadezimalen SHA-256-Hash des **kodierten** Codes in `QDT_MCP_PHONE_ENROLLMENT_SHA256` hinterlegen. `QDT_MCP_PHONE_REQUIRE_SIGNATURES=true` setzen.
3. Auf dem iPhone unter MCP-Freigaben mit Zugangsdaten, TOTP und Freischaltcode koppeln. Danach die Variable `QDT_MCP_PHONE_ENROLLMENT_SHA256` aus der Dienstkonfiguration entfernen und die Signaturpflicht aktiv lassen.
4. Für Erneuerung nach Sitzungsablauf verwendet die App denselben Schlüssel. Bei Verlust des Geräts muss ein Serveroperator den alten Schlüssel und die Freigabesitzung entfernen und einen neuen Freischaltcode bereitstellen. Es gibt dafür keine Konto- oder Webfunktion.

Der öffentliche Geräteschlüssel liegt ohne Ablauf unter `qdt:mcp:phone:{<owner-id>}:public-key` in der für MCP verwendeten Redis-Datenbank. Die Gerätebindung gehört in deren Sicherung. Zur Wiederherstellung bei Geräteverlust entfernt der Serveroperator auch `qdt:mcp:phone:{<owner-id>}:device` und prüft die offenen Freigaben. Bei aktivierter Signaturpflicht und fehlendem Schlüssel bleibt die Freigabe gesperrt.

Die iPhone-App speichert einen gerätegebundenen Secure-Enclave-Schlüssel. Die API prüft den zugehörigen öffentlichen Schlüssel und jede signierte Entscheidung. Die Herkunft des ersten Schlüssels wird durch den separat übergebenen Freischaltcode abgesichert. Eine Remote-Geräteattestierung ist separat zu integrieren, falls sie gefordert wird.
