package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gofiber/fiber/v3"
)

// backupControlError adds a stable code for programs to the text. Everything that
// expects a fiber.Error finds one.
type backupControlError struct {
	http     *fiber.Error
	Code     string
	upstream int // status of the controller, 0 without an answer
}

func (e *backupControlError) Error() string { return e.http.Message }
func (e *backupControlError) Unwrap() error { return e.http }

func backupControlProblem(status int, code, text string) error {
	return &backupControlError{http: fiber.NewError(status, text), Code: code}
}

// Texts are ours: an answer of the controller selects one and is never passed on.
var backupControlTexts = map[string]string{
	"run_active":         "Für dieses Gerät oder Profil läuft oder wartet bereits eine Sicherung, Prüfung oder Wiederherstellung.",
	"maintenance":        "Der Speicher dieses Profils wird gerade gewartet. Bitte später erneut versuchen.",
	"recovery_active":    "Ein Rettungssystem liest gerade aus diesem Speicher.",
	"profile_limits":     "Die Einstellungen des Profils sind ungültig oder überschreiten die Grenzen des Backup Controllers.",
	"name_taken":         "Der Name ist bereits vergeben.",
	"version_conflict":   "Die Daten wurden inzwischen geändert; bitte neu laden.",
	"removed":            "Diese Sicherung wurde bereits entfernt.",
	"source_unavailable": "Diese Sicherung kann von dort nicht gelesen werden.",
	"local_plan_active":  "Für dieses Profil ist ein lokaler Zeitplan aktiv; das schließt diese Einstellung aus.",
	"options_conflict":   "Ausschlüsse und Optionen des Profils schließen einen lokalen Zeitplan aus.",
	"storage_fixed":      "Das Speicherziel eines Profils kann nicht geändert werden.",
	"storage_invalid":    "Das Speicherziel des Profils ist ungültig.",
	"key_reused":         "Diese Anfrage wurde bereits mit anderem Inhalt gesendet.",
	"not_active":         "Der Lauf ist bereits beendet.",
	"agent_outdated":     "Der Agent muss für diese Einstellungen aktualisiert werden.",
	"retention_off":      "Für dieses Profil ist keine Aufbewahrung eingestellt.",
	"retention_on":       "Die Aufbewahrung dieses Profils muss zuerst ausgeschaltet werden.",
	"invalid":            "Der Backup Controller hat die Angaben abgelehnt.",
	"not_found":          "Im Backup Controller nicht gefunden.",
	"conflict":           "Der Backup Controller kann das im jetzigen Zustand nicht ausführen.",
	"busy":               "Der Backup Controller ist ausgelastet. Bitte gleich erneut versuchen.",
	"unavailable":        "Der Backup Controller ist vorübergehend nicht verfügbar.",
	"token_rejected":     "Der Backup Controller hat den API-Schlüssel dieses Standorts abgelehnt.",
	"error":              "Der Backup Controller hat einen Fehler gemeldet.",
}

// backupControlAnswer turns a refusal into our status, code and text. Controllers
// before the codes are told apart by their status alone.
func backupControlAnswer(res *http.Response) error {
	status, code := 502, "error"
	switch res.StatusCode {
	case 400:
		status, code = 400, "invalid"
	case 401, 403:
		code = "token_rejected"
	case 404:
		status, code = 404, "not_found"
	case 409:
		status, code = 409, "conflict"
	case 429:
		status, code = 429, "busy"
	case 503:
		status, code = 503, "unavailable"
	}
	var body struct {
		Code string `json:"code"`
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4096))
	if err == nil && json.Unmarshal(raw, &body) == nil && (status == 400 || status == 409 || status == 503) && backupControlTexts[body.Code] != "" {
		code = body.Code
	}
	return &backupControlError{fiber.NewError(status, backupControlTexts[code]), code, res.StatusCode}
}

func backupControlErrorCode(err error) string {
	var coded *backupControlError
	if errors.As(err, &coded) {
		return coded.Code
	}
	return ""
}
