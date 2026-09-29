package httpapi

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func (s *Server) registerAgentVersions(app *fiber.App) {
	app.Add([]string{fiber.MethodGet, fiber.MethodHead}, "/agents/versions/", s.authenticate, requireRead("can_list_agents", "can_edit_agent"), s.agentVersions)
	app.Post("/agents/update/", s.authenticate, require("can_update_agents"), s.agentUpdate)
}

func (s *Server) agentVersions(c fiber.Ctx) error {
	if c.Method() == fiber.MethodHead {
		return fiber.NewError(405, `Method "HEAD" not allowed.`)
	}
	agents := []struct {
		ID       int64  `json:"id"`
		Hostname string `json:"hostname"`
		AgentID  string `json:"agent_id"`
		Client   string `json:"client"`
		Site     string `json:"site"`
	}{}
	db := s.DB.WithContext(c.Context()).Table("agents_agent a").
		Joins("JOIN clients_site s ON s.id = a.site_id").
		Joins("JOIN clients_client cl ON cl.id = s.client_id")
	if err := agentScope(db, c).Select("a.id,a.hostname,a.agent_id,cl.name AS client,s.name AS site").Scan(&agents).Error; err != nil {
		return err
	}
	return c.JSON(fiber.Map{"versions": []string{s.LatestAgentVersion}, "agents": agents})
}

type agentUpdateRequest struct {
	AgentIDs []string `json:"agent_ids"`
	Version  string   `json:"version"`
}

type agentUpdateTarget struct {
	PK      int64  `gorm:"column:id"`
	AgentID string `gorm:"column:agent_id"`
	Version string `gorm:"column:version"`
	Plat    string `gorm:"column:plat"`
	GoArch  string `gorm:"column:goarch"`
}

func (s *Server) agentUpdate(c fiber.Ctx) error {
	var in agentUpdateRequest
	if err := c.Bind().JSON(&in); err != nil {
		return fiber.NewError(400, "Invalid agent update request.")
	}
	if len(in.AgentIDs) == 0 {
		return c.JSON("ok")
	}
	version := strings.TrimSpace(in.Version)
	if version == "" {
		version = s.LatestAgentVersion
	}
	base, err := installerURL(s.AgentArtifactBaseURL)
	if err != nil {
		return err
	}
	targets := []agentUpdateTarget{}
	db := s.DB.WithContext(c.Context()).Table("agents_agent a").Joins("JOIN clients_site s ON s.id = a.site_id")
	err = agentScope(db, c).
		Where("a.agent_id IN ? AND COALESCE(a.version, '') <> ?", in.AgentIDs, version).
		Select("a.id,a.agent_id,a.version,a.plat,a.goarch").
		Scan(&targets).Error
	if err != nil {
		return err
	}
	for _, target := range targets {
		name, err := qdtAgentArtifactName(version, target.Plat, target.GoArch)
		if err != nil {
			continue
		}
		payload := map[string]any{
			"func": "agentupdate",
			"payload": map[string]string{
				"url":     base + "/" + name,
				"version": version,
				"inno":    name,
			},
		}
		details, err := json.Marshal(payload["payload"])
		if err != nil {
			return err
		}
		if err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("DELETE FROM logs_pendingaction WHERE agent_id = ? AND action_type = 'agentupdate' AND status = 'pending'", target.PK).Error; err != nil {
				return err
			}
			return tx.Exec("INSERT INTO logs_pendingaction (agent_id,entry_time,action_type,status,details) VALUES (?, ?, 'agentupdate', 'pending', ?::jsonb)", target.PK, time.Now().UTC(), string(details)).Error
		}); err != nil {
			return err
		}
		if s.NATS != nil {
			_ = s.NATS.Publish(c.Context(), target.AgentID, payload, 10*time.Second)
		}
	}
	return c.JSON("ok")
}

func qdtAgentArtifactName(version, platform, arch string) (string, error) {
	if arch == "" {
		return "", fiber.NewError(400, "Agent architecture is missing.")
	}
	name := "qdt-rmm-agent-" + platform + "-" + arch
	switch platform {
	case "windows":
		if arch != "amd64" && arch != "386" {
			return "", fiber.NewError(400, "Unsupported Windows agent architecture.")
		}
		return "tacticalagent-v" + version + "-windows-" + arch + ".exe", nil
	case "linux", "darwin":
		if arch != "amd64" && arch != "arm64" {
			return "", fiber.NewError(400, "Unsupported agent architecture.")
		}
		return name, nil
	default:
		return "", fiber.NewError(400, "Unsupported agent platform.")
	}
}
