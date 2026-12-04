package httpapi

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
)

// Directory data passes through on its way to the page. It is neither stored nor
// logged nor audited; the agent checks and limits every request itself.

const (
	backupSystemState     = "image://windows/systemstate"
	backupControlADReply  = 768 << 10         // below the message limit
	backupControlADAnswer = 110 * time.Second // longer than the agent works
)

// Fields each operation may carry to the agent. All but the status name the user;
// the agent lets only the one who opened a session use it.
var backupControlADFields = map[string][]string{
	"guide":      {"kind", "scope", "dn", "confirm"},
	"close":      {},
	"list":       {"session", "confirm", "base"},
	"search":     {"session", "confirm", "query"},
	"compare":    {"session", "confirm", "guid"},
	"gpos":       {"session", "confirm"},
	"gpo-export": {"session", "confirm", "guid"},
	"apply":      {"session", "guid", "confirm", "action", "names", "groups", "members"},
}

func (s *Server) registerBackupControlAD(app *fiber.App, base string) {
	app.Get(base+"agents/:agent_id/ad/", s.authenticate, backupControlReadPermission, s.backupControlADStatus)
	// Device and recovery point are part of the path, so the audit names both.
	app.Post(base+"agents/:agent_id/runs/:run_id/ad/open/", s.authenticate, require("can_restore_backups"), s.auditBackupControl("ad-open"), s.backupControlADOpen)
	for name := range backupControlADFields {
		app.Post(base+backupControlADPath(name), s.authenticate, require("can_restore_backups"), s.auditBackupControl("ad-"+name), s.backupControlAD(name))
	}
}

func backupControlADPath(operation string) string {
	if operation == "guide" || operation == "close" {
		return "agents/:agent_id/ad/" + operation + "/"
	}
	return "agents/:agent_id/runs/:run_id/ad/" + operation + "/"
}

func backupControlADUser(c fiber.Ctx) string {
	return strconv.FormatInt(int64(principal(c).User.ID), 10)
}

func (s *Server) backupControlADAgent(c fiber.Ctx) (string, error) {
	site, err := s.backupControlSite(c)
	if err != nil {
		return "", err
	}
	agent := c.Params("agent_id")
	if !backupControlAgentID.MatchString(agent) {
		return "", fiber.ErrNotFound
	}
	var n int64
	if s.DB.WithContext(c.Context()).Table("agents_agent").Where("site_id=? AND agent_id=?", site, agent).Count(&n).Error != nil {
		return "", fiber.ErrServiceUnavailable
	}
	if n != 1 {
		return "", fiber.ErrNotFound
	}
	return agent, nil
}

// backupControlADCapable refuses agents that do not know the request, or have not
// released what it needs. It answers whether saved objects are released.
func (s *Server) backupControlADCapable(c fiber.Ctx, agent, operation string) (objects bool, err error) {
	if s.NATS == nil {
		return false, fiber.NewError(503, "Agent-Nachrichten nicht eingerichtet.")
	}
	status, err := s.NATS.Request(c.Context(), agent, map[string]any{"func": "backup_key_status"}, 5*time.Second)
	if err != nil {
		return false, backupControlProblem(503, "agent_offline", "Das Gerät ist nicht erreichbar.")
	}
	caps, _ := status.(map[string]any)
	if caps["active_directory"] != true {
		return false, backupControlProblem(409, "agent_outdated", "Active Directory: Der Agent auf diesem Gerät ist zu alt oder läuft nicht unter Windows.")
	}
	if c.Method() != fiber.MethodGet && caps["active_directory_owner"] != true {
		return false, backupControlProblem(409, "agent_outdated", "Active Directory: Der Agent auf diesem Gerät bindet Sitzungen noch nicht an den Benutzer und muss aktualisiert werden.")
	}
	if caps["secure_transport"] != true {
		return false, backupControlProblem(409, "insecure", "Das Gerät ist nicht über eine geprüfte TLS-Verbindung angebunden.")
	}
	objects = caps["active_directory_objects"] == true
	if !objects && !slices.Contains([]string{"status", "guide", "close"}, operation) {
		return false, backupControlProblem(409, "ad_objects_locked", "Einzelne AD-Objekte und Gruppenrichtlinien aus Sicherungen sind auf diesem Gerät noch nicht freigegeben.")
	}
	return objects, nil
}

func (s *Server) backupControlADAsk(c fiber.Ctx, agent, repo string, run int64, payload map[string]string, more ...func(map[string]any)) error {
	c.Set("Cache-Control", "no-store")
	reply, err := s.NATS.Request(c.Context(), agent, map[string]any{"func": "backup_ad", "repo_id": repo, "id": run, "payload": payload}, backupControlADAnswer)
	if err != nil {
		return backupControlProblem(504, "timeout", "Das Gerät hat nicht rechtzeitig geantwortet. Vor einer Wiederholung den Stand prüfen.")
	}
	result, ok := reply.(map[string]any)
	if !ok {
		return fiber.ErrBadGateway
	}
	if result["error"] != nil {
		c.Locals("backup_control_result", "refused")
		text, _ := result["error"].(string)
		if text == "" || utf8.RuneCountInString(text) > 300 || strings.IndexFunc(text, unicode.IsControl) >= 0 {
			return fiber.ErrBadGateway
		}
		return backupControlProblem(409, "ad_refused", text)
	}
	for _, add := range more {
		add(result)
	}
	raw, err := json.Marshal(result)
	if err != nil || len(raw) > backupControlADReply {
		return fiber.ErrBadGateway
	}
	c.Set("Content-Type", "application/json")
	return c.Send(raw)
}

func (s *Server) backupControlADStatus(c fiber.Ctx) error {
	agent, err := s.backupControlADAgent(c)
	if err != nil {
		return err
	}
	objects, err := s.backupControlADCapable(c, agent, "status")
	if err != nil {
		return err
	}
	return s.backupControlADAsk(c, agent, "", 0, map[string]string{"operation": "status"}, func(result map[string]any) { result["objects_released"] = objects })
}

func (s *Server) backupControlAD(operation string) fiber.Handler {
	return func(c fiber.Ctx) error {
		agent, err := s.backupControlADAgent(c)
		if err != nil {
			return err
		}
		payload := map[string]string{}
		if err = backupControlDecode(c, &payload); err != nil {
			return err
		}
		if payload == nil { // JSON null
			return fiber.ErrBadRequest
		}
		for name, value := range payload {
			if !slices.Contains(backupControlADFields[operation], name) || len(value) > 16<<10 || !utf8.ValidString(value) {
				return fiber.ErrBadRequest
			}
		}
		if slices.Contains(backupControlADFields[operation], "confirm") && strings.TrimSpace(payload["confirm"]) == "" {
			return fiber.NewError(400, "Zur Bestätigung den vollständigen Domänennamen eingeben.")
		}
		if operation == "apply" {
			if !slices.Contains([]string{"reanimate", "attributes", "memberships"}, payload["action"]) {
				return fiber.ErrBadRequest
			}
			c.Locals("backup_control_result", payload["action"])
		}
		if _, err = s.backupControlADCapable(c, agent, operation); err != nil {
			return err
		}
		var run int64
		if c.Params("run_id") != "" {
			if run, err = strconv.ParseInt(c.Params("run_id"), 10, 64); err != nil || run < 1 {
				return fiber.ErrNotFound
			}
		}
		payload["user"] = backupControlADUser(c)
		if operation == "close" && principal(c).Can("can_edit_core_settings") {
			payload["override"] = "1"
		}
		payload["operation"] = strings.ReplaceAll(operation, "-", "_")
		return s.backupControlADAsk(c, agent, "", run, payload)
	}
}

// backupControlADOpen starts or polls a session. Every call renews the read grant.
func (s *Server) backupControlADOpen(c fiber.Ctx) error {
	var input struct {
		SourceLocation string `json:"source_location"`
		Confirm        string `json:"confirm"`
	}
	if err := backupControlDecode(c, &input); err != nil {
		return err
	}
	if strings.TrimSpace(input.Confirm) == "" || len(input.Confirm) > 300 {
		return fiber.NewError(400, "Zur Bestätigung den vollständigen Domänennamen eingeben.")
	}
	agent := c.Params("agent_id")
	client, _, source, err := s.backupControlRecoverySource(c, agent, input.SourceLocation)
	if err != nil {
		return err
	}
	defer client.client.CloseIdleConnections()
	if input.SourceLocation == "online" && source.PrunedAt != nil {
		return backupControlBrowseError(c, "removed")
	}
	if _, err = s.backupControlADCapable(c, agent, "open"); err != nil {
		return err
	}
	var grant struct {
		RepoID    string    `json:"repo_id"`
		DataToken string    `json:"data_token"`
		DataURL   string    `json:"data_url"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	err = client.call(c.Context(), "POST", "/v1/runs/"+strconv.FormatInt(source.ID, 10)+"/browse-grant", "", map[string]string{"agent_id": agent, "source_location": input.SourceLocation}, &grant)
	if err != nil {
		var refused *fiber.Error
		if errors.As(err, &refused) && refused.Code == 404 {
			return backupControlBrowseError(c, "controller_outdated")
		}
		if errors.As(err, &refused) && refused.Code == 409 {
			return backupControlBrowseError(c, "unavailable")
		}
		return err
	}
	if grant.RepoID != source.RepoID || !backupControlUUID.MatchString(source.RepoID) {
		return fiber.ErrBadGateway
	}
	payload := map[string]string{"operation": "open", "source_location": input.SourceLocation, "user": backupControlADUser(c), "confirm": input.Confirm}
	if input.SourceLocation == "online" {
		if _, err = backupControlOrigin(grant.DataURL); err != nil || !grant.ExpiresAt.After(time.Now()) || !backupControlReadOnly(grant.DataToken, source) {
			return fiber.ErrBadGateway
		}
		payload["data_token"], payload["data_url"], payload["expires_at"] = grant.DataToken, grant.DataURL, grant.ExpiresAt.UTC().Format(time.RFC3339)
	} else {
		payload["destination_path"], payload["manifest_sha256"] = source.ProfileSnapshot.DestinationPath, source.LocalManifestSHA256
	}
	return s.backupControlADAsk(c, agent, source.RepoID, source.ID, payload)
}
