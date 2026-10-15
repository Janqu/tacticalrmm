package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

var codeSignHTTPClient = &http.Client{Timeout: 15 * time.Second}

// registerCodeSignWrites adds CodeSign PATCH/POST; GET/DELETE are in coreRoutes.
func (s *Server) registerCodeSignWrites(app *fiber.App) {
	checkURL := "https://agents.tacticalrmm.com/api/v2/checktoken" // settings.CHECK_TOKEN_URL
	if base := strings.TrimRight(strings.TrimSpace(os.Getenv("AGENT_BASE_URL")), "/"); base != "" {
		checkURL = base + "/api/v2/checktoken"
	}
	app.Patch("/core/codesign/", s.authenticate, require("can_code_sign"), func(c fiber.Ctx) error { return s.saveCodeSignToken(c, checkURL) })
	app.Post("/core/codesign/", s.authenticate, require("can_code_sign"), func(c fiber.Ctx) error { return s.codeSignAgents(c, checkURL) })
}

// checkCodeSignToken posts like CodeSignToken.is_valid / CodeSign.patch.
func (s *Server) checkCodeSignToken(ctx context.Context, checkURL, token string) (int, []byte, error) {
	endpoint, err := url.Parse(s.AgentAPIURL)
	if err != nil || endpoint.Hostname() == "" {
		return 0, nil, errors.New("API hostname is not configured")
	}
	body, err := json.Marshal(map[string]string{"token": token, "api": endpoint.Hostname()})
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, checkURL, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := codeSignHTTPClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	return res.StatusCode, data, err
}

// codeSignRet is r.json()["ret"]; ok is false where Python raises.
func codeSignRet(body []byte) (any, bool) {
	var payload map[string]any
	if json.Unmarshal(body, &payload) != nil || payload == nil {
		return nil, false
	}
	ret, ok := payload["ret"]
	return ret, ok
}

// saveCodeSignToken is CodeSign.patch. CodeSignToken is not audited.
func (s *Server) saveCodeSignToken(c fiber.Ctx, checkURL string) error {
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	var token string
	if raw, ok := input["token"]; !ok || jsonType(raw) != "str" || json.Unmarshal(raw, &token) != nil {
		return errors.New(`request.data["token"].strip() failed`) // Django: 500
	}
	token = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(token), " ", ""))
	if _, ok := pythonUUID(token); !ok { // validators.uuid
		return c.Status(400).JSON("Invalid token format.")
	}
	status, body, err := s.checkCodeSignToken(c.Context(), checkURL, token)
	if err != nil {
		// Django returns str(exception); transport details are not exposed here.
		return c.Status(400).JSON("Unable to contact the code signing service.")
	}
	switch status {
	case 400, 401:
		ret, ok := codeSignRet(body)
		if !ok {
			return errors.New("invalid code signing service response") // Django: 500
		}
		return c.Status(400).JSON(ret)
	case 200:
		if utf8.RuneCountInString(token) > 255 {
			return errors.New("token exceeds CodeSignToken.token max_length") // Django: DataError
		}
		err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
			var ids []int64
			if err := tx.Raw("SELECT id FROM core_codesigntoken ORDER BY id LIMIT 1 FOR UPDATE").Scan(&ids).Error; err != nil {
				return err
			}
			if len(ids) == 0 {
				return tx.Exec("INSERT INTO core_codesigntoken (token) VALUES (?)", token).Error
			}
			return tx.Exec("UPDATE core_codesigntoken SET token = ? WHERE id = ?", token, ids[0]).Error
		})
		if err != nil {
			return err
		}
		return c.JSON("Token was saved")
	}
	ret, ok := codeSignRet(body)
	if !ok {
		ret = "Something went wrong"
	}
	return c.Status(400).JSON(ret)
}

// codeSignAgents is CodeSign.post up to token_is_valid(). Django then forces
// agentupdate on every agent with upstream code-signed builds from the
// amidaware CDN; QDT agents update from QDT artifacts (/agents/update/), so a
// valid token is answered with 501 instead of replacing the agents.
func (s *Server) codeSignAgents(c fiber.Ctx, checkURL string) error {
	row, err := readRow(s.DB.WithContext(c.Context()), "core_codesigntoken", 0, false)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	token, _ := row["token"].(string)
	valid := false
	if token != "" {
		status, _, err := s.checkCodeSignToken(c.Context(), checkURL, token)
		valid = err == nil && status == 200
	}
	if !valid {
		return c.Status(400).JSON("Invalid token")
	}
	return fiber.NewError(501, "Code-signed upstream agent updates are not used by QDT agents; use the agent update function instead.")
}
