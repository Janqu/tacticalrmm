package httpapi

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func (s *Server) statusAgent(c fiber.Ctx) (int64, error) {
	p := c.Locals(agentCallbackPrincipalKey{}).(*accounts.AgentTokenPrincipal)
	if p.AgentID == nil {
		return 0, agentNotFound()
	}
	var id string
	if err := s.DB.WithContext(c.Context()).Table("agents_agent").Select("agent_id").Where("id = ?", *p.AgentID).Scan(&id).Error; err != nil {
		return 0, err
	}
	if id == "" || (c.Params("agentid") != "" && c.Params("agentid") != id) {
		return 0, agentNotFound()
	}
	return *p.AgentID, nil
}

func (s *Server) agentStatusConfig(c fiber.Ctx) error {
	if _, err := s.statusAgent(c); err != nil {
		return err
	}
	return c.JSON(s.agentCheckinPayload())
}

func (s *Server) agentStartup(c fiber.Ctx) error {
	id, err := s.statusAgent(c)
	if err != nil {
		return err
	}
	if err := s.DB.WithContext(c.Context()).Table("agents_agent").Where("id = ?", id).Update("last_seen", time.Now().UTC()).Error; err != nil {
		return err
	}
	return c.JSON("ok")
}

func (s *Server) agentSoftwareReport(c fiber.Ctx) error {
	id, err := s.statusAgent(c)
	if err != nil {
		return err
	}
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	data := input["software"]
	var rows []map[string]any
	if len(data) > 2<<20 || jsonType(data) != "list" || json.Unmarshal(data, &rows) != nil || len(rows) > 10000 {
		return validationError{"software": {"Expected an array of up to 10000 software records."}}
	}
	for _, row := range rows {
		if len(row) == 0 {
			return validationError{"software": {"Software records must be nonempty objects."}}
		}
		for _, field := range []string{"name", "version", "publisher", "install_date", "size", "source", "location", "uninstall"} {
			if value, exists := row[field]; exists {
				if _, ok := value.(string); !ok {
					return validationError{"software": {"Software text fields must be strings."}}
				}
			}
		}
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		// Serialize reports for this agent even when no software row exists yet.
		if err := lockAgentSoftware(tx, id); err != nil {
			return err
		}
		var pk int64
		if err := tx.Table("software_installedsoftware").Select("id").Where("agent_id = ?", id).Limit(1).Scan(&pk).Error; err != nil {
			return err
		}
		if pk == 0 {
			return tx.Exec("INSERT INTO software_installedsoftware (agent_id,software) VALUES (?,?::jsonb)", id, string(data)).Error
		}
		return tx.Exec("UPDATE software_installedsoftware SET software=?::jsonb WHERE id=?", string(data), pk).Error
	})
	if err != nil {
		return err
	}
	return c.JSON("ok")
}

// lockAgentSoftware serializes software inventory writers for one agent without
// locking agents_agent, whose row check-ins and telemetry update constantly.
func lockAgentSoftware(tx *gorm.DB, agentPK int64) error {
	if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?,0))", fmt.Sprintf("software:%d", agentPK)).Error; err != nil {
		return fmt.Errorf("lock software inventory %d: %w", agentPK, err)
	}
	return nil
}
