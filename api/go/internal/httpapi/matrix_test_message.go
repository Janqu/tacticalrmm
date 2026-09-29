package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/gofiber/fiber/v3"
)

func (s *Server) registerMatrixTestMessage(app *fiber.App) {
	app.Post("/alerts/channels/matrix/:pk<regex(^[0-9]+$)>/test/", s.authenticate,
		matrixTestPermission, s.matrixTestMessage)
}

func matrixTestPermission(c fiber.Ctx) error {
	p := principal(c)
	if p.User.AgentID != nil || p.User.IsInstallerUser || !p.Can("can_edit_core_settings") || !p.Can("can_view_global_keystore") {
		return errForbidden()
	}
	return c.Next()
}

func (s *Server) matrixTestMessage(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	var channel struct{ Homeserver, RoomID, TokenKey string }
	db := s.DB.WithContext(c.Context())
	if err := db.Table("alerts_matrixchannel").Select("homeserver,room_id,token_key").Where("id=?", id).Take(&channel).Error; err != nil {
		return lookupError(err, "Matrix channel")
	}
	var tokens []string
	if err := db.Table("core_globalkvstore").Where("name=?", channel.TokenKey).Limit(2).Pluck("value", &tokens).Error; err != nil {
		return err
	}
	if len(tokens) != 1 || strings.TrimSpace(tokens[0]) == "" {
		return c.Status(400).JSON(fiber.Map{"detail": "Kein eindeutiger, gefüllter globaler Schlüssel für den Bot-Token vorhanden."})
	}
	err = sendMatrixMessage(c.Context(), http.DefaultClient, channel.Homeserver, channel.RoomID,
		strings.TrimSpace(tokens[0]), "QDT RMM · Testnachricht für den Matrix-Alarmkanal", rand.Text())
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"detail": err.Error()})
	}
	return c.JSON(fiber.Map{"detail": "Testnachricht gesendet."})
}

// Check encryption before sending: an encrypted room must never receive plaintext.
// A caller retrying a delivery must retain its transaction ID for Matrix deduplication.
func sendMatrixMessage(ctx context.Context, client *http.Client, server, room, token, body, transaction string) error {
	u, err := url.Parse(server)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return errors.New("Homeserver muss eine HTTPS-Adresse ohne Pfad oder Zugangsdaten sein.")
	}
	roomName, roomServer, ok := strings.Cut(strings.TrimPrefix(room, "!"), ":")
	if !strings.HasPrefix(room, "!") || !ok || roomName == "" || roomServer == "" ||
		strings.ContainsAny(room, "/") || strings.IndexFunc(room, unicode.IsSpace) >= 0 {
		return errors.New("Eine Matrix-Raum-ID (!…:server) ist erforderlich.")
	}
	if token == "" || strings.IndexFunc(token, unicode.IsSpace) >= 0 || transaction == "" {
		return errors.New("Bot-Token oder Transaktions-ID fehlt oder ist ungültig.")
	}
	bounded := *client
	bounded.Timeout = 15 * time.Second
	bounded.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	base := strings.TrimRight(server, "/") + "/_matrix/client/v3/rooms/" + url.PathEscape(room)
	request := func(method, path string, payload []byte) (int, map[string]json.RawMessage, error) {
		req, err := http.NewRequestWithContext(ctx, method, base+path, bytes.NewReader(payload))
		if err != nil {
			return 0, nil, errors.New("Ungültige Matrix-Anfrage.")
		}
		req.Header.Set("Authorization", "Bearer "+token)
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		response, err := bounded.Do(req)
		if err != nil {
			// Never return URLs, headers or server bodies containing credentials.
			return 0, nil, errors.New("Matrix nicht erreichbar.")
		}
		defer response.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(response.Body, 65537))
		var result map[string]json.RawMessage
		if err != nil || len(raw) > 65536 || json.Unmarshal(raw, &result) != nil {
			return response.StatusCode, nil, errors.New("Ungültige Matrix-Serverantwort.")
		}
		return response.StatusCode, result, nil
	}
	status, state, err := request(http.MethodGet, "/state/m.room.encryption", nil)
	if err != nil {
		return err
	}
	if status == 200 {
		return errors.New("Verschlüsselter Raum: Versand benötigt einen E2EE-fähigen Bot.")
	}
	var code string
	_ = json.Unmarshal(state["errcode"], &code)
	if status != 404 || code != "M_NOT_FOUND" {
		return fmt.Errorf("Raumprüfung fehlgeschlagen (HTTP %d). Bot-Mitgliedschaft prüfen.", status)
	}
	payload, err := json.Marshal(map[string]string{"msgtype": "m.notice", "body": body})
	if err != nil {
		return err
	}
	status, result, err := request(http.MethodPut, "/send/m.room.message/"+url.PathEscape(transaction), payload)
	if err != nil {
		return err
	}
	var event string
	_ = json.Unmarshal(result["event_id"], &event)
	if status != 200 || event == "" {
		return fmt.Errorf("Matrix-Versand fehlgeschlagen (HTTP %d).", status)
	}
	return nil
}
