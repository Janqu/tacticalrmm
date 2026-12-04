package httpapi

import (
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
)

var errBackupControlNoWork = errors.New("no queued backup")
var backupControlAgentID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

func (s *Server) backupControlAgentCallback(c fiber.Ctx) error {
	attachmentHeaders(c)
	user, ok := c.Locals(agentCallbackPrincipalKey{}).(*accounts.AgentTokenPrincipal)
	if !ok || user.AgentID == nil {
		return agentNotFound()
	}
	var agent struct {
		AgentID string
		SiteID  int64
	}
	if err := s.DB.WithContext(c.Context()).Table("agents_agent").Select("agent_id,site_id").Where("id=?", *user.AgentID).Take(&agent).Error; err != nil {
		return agentNotFound()
	}
	if !backupControlAgentID.MatchString(agent.AgentID) {
		return agentNotFound()
	}
	var row backupControlConnection
	if err := s.attachmentDB(c).Table("qdt_backup_control_connection").Where("site_id=? AND enabled=true", agent.SiteID).Take(&row).Error; err != nil {
		return fiber.ErrNotFound
	}
	client, err := s.backupControlClientFor(row)
	if err != nil {
		return err
	}
	defer client.client.CloseIdleConnections()
	if err = client.identity(c.Context()); err != nil {
		return err
	}
	action := "claim"
	path := "/v1/operator/agents/" + url.PathEscape(agent.AgentID)
	if raw := c.Params("run_id"); raw != "" {
		id, e := strconv.ParseInt(raw, 10, 64)
		if e != nil || id < 1 {
			return fiber.ErrNotFound
		}
		action = strings.TrimSuffix(c.Path(), "/")
		action = action[strings.LastIndex(action, "/")+1:]
		path += "/runs/" + strconv.FormatInt(id, 10)
	}
	path += "/" + action
	var input any
	var hooks []backupControlHookRow
	lease := ""
	switch action {
	case "claim":
		value := new(struct {
			LeaseToken        string `json:"lease_token"`
			RecoveryJobs      bool   `json:"recovery_jobs"`
			LocalCopyRecovery bool   `json:"local_copy_recovery"`
			Excludes          bool   `json:"excludes,omitempty"`
			Includes          bool   `json:"includes,omitempty"`
			OnError           bool   `json:"on_error,omitempty"`
			UploadLimit       bool   `json:"upload_limit,omitempty"`
			OnBattery         bool   `json:"on_battery,omitempty"`
			// For us only: the controller has nothing to do with scripts.
			Hooks *bool `json:"control_hooks,omitempty"`
		})
		if err = backupControlDecode(c, value); err != nil {
			return err
		}
		if hooks, err = backupControlHookRows(s.attachmentDB(c), agent.SiteID, agent.AgentID); err != nil {
			return fiber.NewError(503, "Skripte nicht verfügbar.")
		}
		// An agent that lost the capability must not leave scripts out silently.
		if len(hooks) > 0 && (value.Hooks == nil || !*value.Hooks) {
			return backupControlProblem(409, "agent_outdated", "Für dieses Gerät sind Skripte eingerichtet, die der Agent nicht unterstützt.")
		}
		value.Hooks = nil
		lease = value.LeaseToken
		input = value
	case "local-commit":
		value := new(struct {
			LeaseToken     string `json:"lease_token"`
			ManifestSHA256 string `json:"manifest_sha256"`
		})
		if err = backupControlDecode(c, value); err != nil {
			return err
		}
		if !backupBlobPattern.MatchString(value.ManifestSHA256) {
			return fiber.ErrBadRequest
		}
		input = value
	case "data-token":
		value := new(struct {
			LeaseToken string `json:"lease_token"`
		})
		if err = backupControlDecode(c, value); err != nil {
			return err
		}
		input = value
	case "renew":
		value := new(struct {
			LeaseToken    string                      `json:"lease_token"`
			BytesUploaded *int64                      `json:"bytes_uploaded"`
			Progress      *backupControlProgressInput `json:"progress,omitempty"`
			Events        []backupControlEventInput   `json:"events,omitempty"`
		})
		if err = backupControlDecode(c, value); err != nil {
			return err
		}
		if value.BytesUploaded == nil || *value.BytesUploaded < 0 {
			return fiber.ErrBadRequest
		}
		input = value
	case "finish":
		value := new(struct {
			LeaseToken     string                       `json:"lease_token"`
			BytesUploaded  *int64                       `json:"bytes_uploaded"`
			Status         string                       `json:"status"`
			Message        string                       `json:"message"`
			RecoveryResult *backupControlRecoveryResult `json:"recovery_result,omitempty"`
			BytesTotal     *int64                       `json:"bytes_total,omitempty"`
			Files          *int64                       `json:"files,omitempty"`
			Events         []backupControlEventInput    `json:"events,omitempty"`
		})
		if err = backupControlDecode(c, value); err != nil {
			return err
		}
		if value.BytesUploaded == nil || *value.BytesUploaded < 0 {
			return fiber.ErrBadRequest
		}
		input = value
	default:
		return fiber.ErrNotFound
	}
	if action == "data-token" {
		var run backupControlRun
		if err = client.call(c.Context(), "GET", "/v1/runs/"+c.Params("run_id"), "", nil, &run); err != nil {
			return err
		}
		if err = s.backupControlAgentRun(c, run, agent.AgentID, agent.SiteID); err != nil {
			return err
		}
		var grant struct {
			DataToken string    `json:"data_token"`
			DataURL   string    `json:"data_url"`
			ExpiresAt time.Time `json:"expires_at"`
		}
		if err = client.call(c.Context(), "POST", path, "", input, &grant); err != nil {
			return err
		}
		if _, err = backupControlOrigin(grant.DataURL); err != nil || grant.DataToken == "" || !grant.ExpiresAt.After(time.Now()) {
			return fiber.ErrBadGateway
		}
		return c.JSON(grant)
	}
	var run backupControlRun
	err = client.call(c.Context(), "POST", path, "", input, &run)
	if errors.Is(err, errBackupControlNoWork) {
		return c.SendStatus(204)
	}
	if err != nil {
		return err
	}
	if err = s.backupControlAgentRun(c, run, agent.AgentID, agent.SiteID); err != nil {
		return err
	}
	if action == "finish" && run.Task != nil && backupDatabaseMarker.MatchString(run.Task.RestorePath) {
		if err = backupDatabaseFinished(s.attachmentDB(c), agent.SiteID, agent.AgentID, run.ID); err != nil {
			return fiber.ErrServiceUnavailable // the agent reports again
		}
	}
	if action == "claim" && run.Status == "running" {
		reason, err := backupControlVet(s.attachmentDB(c), row, run, hooks, lease)
		if err != nil {
			return fiber.NewError(503, "Auftragsprüfung nicht verfügbar.")
		}
		var restore *backupDatabaseInstruction
		if reason == "" && run.Task != nil && backupDatabaseMarker.MatchString(run.Task.RestorePath) {
			// Any other agent takes the marker for a folder. A device that does not
			// answer claims again under the same lease.
			if err = s.backupDatabaseCaps(c, agent.AgentID); backupPlanStatus(err) == 409 {
				return s.backupControlRefuse(c.Context(), client, run, agent.AgentID, lease, backupControlTooOld)
			} else if err != nil {
				return err
			}
			if restore, err = backupDatabaseClaim(s.attachmentDB(c), agent.SiteID, agent.AgentID, run); err != nil {
				return fiber.NewError(503, "Auftragsprüfung nicht verfügbar.")
			}
			if restore == nil { // the marker alone orders nothing
				reason = backupControlUnordered
			}
		}
		if reason != "" {
			return s.backupControlRefuse(c.Context(), client, run, agent.AgentID, lease, reason)
		}
		if restore != nil {
			return c.JSON(struct {
				backupControlRun
				Database *backupDatabaseInstruction `json:"rmm_database_restore"`
			}{run, restore})
		}
	}
	// Decoding into our own type dropped whatever else the controller answered.
	if scripts := s.backupControlClaimHooks(s.attachmentDB(c), hooks, *user.AgentID, run); scripts != nil {
		return c.JSON(struct {
			backupControlRun
			Hooks map[string]any `json:"rmm_hooks"`
		}{run, scripts})
	}
	return c.JSON(run)
}

func (s *Server) backupControlConfigureAgent(c fiber.Ctx) error {
	site, err := s.backupControlSite(c)
	if err != nil {
		return err
	}
	agent := c.Params("agent_id")
	if !backupControlAgentID.MatchString(agent) {
		return fiber.ErrNotFound
	}
	var n int64
	if err = s.DB.WithContext(c.Context()).Table("agents_agent").Where("site_id=? AND agent_id=?", site, agent).Count(&n).Error; err != nil {
		return fiber.ErrServiceUnavailable
	}
	if n != 1 {
		return fiber.ErrNotFound
	}
	row, err := s.backupControlLoad(c, site)
	if err != nil {
		return err
	}
	if !row.Enabled {
		return backupControlProblem(409, "disabled", "Verbindung ist deaktiviert.")
	}
	client, err := s.backupControlClientFor(row)
	if err != nil {
		return err
	}
	defer client.client.CloseIdleConnections()
	if err = client.identity(c.Context()); err != nil {
		return err
	}
	if err = s.backupControlConnectAgent(c, agent); err != nil {
		return err
	}
	return c.JSON(fiber.Map{"configured": true})
}

func (s *Server) backupControlConnectAgent(c fiber.Ctx, agent string) error {
	if s.NATS == nil {
		return fiber.NewError(503, "Agent-Nachrichten nicht eingerichtet.")
	}
	base, err := backupControlOrigin(s.backupAPIURL(c))
	if err != nil {
		return fiber.NewError(503, "RMM-Agent-URL muss eine HTTPS-Adresse sein.")
	}
	reply, err := s.NATS.Request(c.Context(), agent, map[string]any{"func": "backup_control", "endpoint": base + "/qdt_backup/control/agent/"}, 10*time.Second)
	if err != nil {
		return backupControlProblem(503, "agent_offline", "Agent nicht erreichbar oder nicht aktuell.")
	}
	result, ok := reply.(map[string]any)
	if !ok || result["configured"] != true {
		return backupControlProblem(409, "agent_outdated", "Agent unterstützt Backup-Control noch nicht.")
	}
	return nil
}

func (s *Server) backupControlAgentRun(c fiber.Ctx, run backupControlRun, agent string, site int64) error {
	if run.AgentID != agent || run.ProfileSnapshot.AgentID != agent {
		return fiber.ErrBadGateway
	}
	if run.Task != nil {
		var n int64
		if err := s.DB.WithContext(c.Context()).Table("agents_agent").Where("site_id=? AND agent_id=?", site, run.Task.SourceAgentID).Count(&n).Error; err != nil {
			return fiber.ErrServiceUnavailable
		}
		if n != 1 {
			return fiber.ErrNotFound
		}
	}
	return nil
}
