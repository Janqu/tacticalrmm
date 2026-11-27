package httpapi

import (
	"errors"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type siemSiteMute struct {
	ID              int64     `json:"id"`
	SiteID          int64     `json:"site_id"`
	Vector          string    `json:"vector"`
	DestinationIP   string    `json:"destination_ip"`
	DestinationPort int       `json:"destination_port"`
	CreatedAt       time.Time `json:"created_at"`
}

const siemMuteMatch = `m.site_id = e.site_id AND m.vector = e.vector
	AND m.destination_ip = e.destination_ip AND m.destination_port = e.destination_port`

func (s *Server) registerSIEMExceptions(app *fiber.App) {
	app.Get("/alerts/siem/mutes/", s.authenticate, s.listSIEMSiteMutes)
	app.Delete("/alerts/siem/mutes/:pk<regex(^[0-9]+$)>/", s.authenticate, s.deleteSIEMSiteMute)
	app.Post("/alerts/siem/:pk<regex(^[0-9]+$)>/mute/", s.authenticate, s.createSIEMSiteMute)
}

func canManageSIEMMutes(c fiber.Ctx) bool {
	p := principal(c)
	return !p.User.IsInstallerUser && p.User.AgentID == nil && p.Can("can_list_alerts") && p.Can("can_manage_alerts")
}

func (s *Server) excludeSIEMExceptions(query *gorm.DB, c fiber.Ctx) *gorm.DB {
	if c.Query("include_muted") == "true" {
		return query
	}
	return query.Where("NOT EXISTS (SELECT 1 FROM go_siem_site_mute m WHERE " + siemMuteMatch + ")")
}

func siemMuteAllowedSites(db *gorm.DB, c fiber.Ctx) *gorm.DB {
	return clientSiteScope(db.Session(&gorm.Session{NewDB: true}).Table("clients_site x"), c, false, false).Select("x.id")
}

func siemMuteTarget(db *gorm.DB, c fiber.Ctx, id int64) *gorm.DB {
	query := db.Table("go_siem_alert e").
		Joins("JOIN agents_agent a ON a.id = e.agent_id JOIN clients_site s ON s.id = e.site_id AND s.id = a.site_id").
		Where("e.id = ? AND e.direction = 'outbound' AND e.destination_ip <> ''", id).
		Where("e.destination_port BETWEEN 1 AND 65535 AND e.vector IN ?", []string{"outbound_sensitive_service", "outbound_beacon"})
	return agentScope(query, c)
}

func (s *Server) siemMuteInfo(c fiber.Ctx, id int64) (int64, bool, error) {
	db := s.DB.WithContext(c.Context())
	var info struct{ MuteID int64 }
	err := siemMuteTarget(db, c, id).Joins("LEFT JOIN go_siem_site_mute m ON " + siemMuteMatch).
		Select("COALESCE(m.id, 0) AS mute_id").Take(&info).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, false, nil
	}
	return info.MuteID, canManageSIEMMutes(c), err
}

func (s *Server) listSIEMSiteMutes(c fiber.Ctx) error {
	if !canManageSIEMMutes(c) {
		return errForbidden()
	}
	site, err := strconv.ParseInt(c.Query("site_id"), 10, 64)
	if err != nil || site <= 0 {
		return fiber.NewError(400, "A valid site_id is required.")
	}
	after, err := strconv.ParseInt(c.Query("after", "0"), 10, 64)
	if err != nil || after < 0 {
		return fiber.NewError(400, "A valid after cursor is required.")
	}
	db := s.DB.WithContext(c.Context())
	rows := []siemSiteMute{}
	err = db.Table("go_siem_site_mute").Where("site_id = ? AND id > ?", site, after).
		Where("site_id IN (?)", siemMuteAllowedSites(db, c)).Order("id").Limit(100).Find(&rows).Error
	if err != nil {
		return err
	}
	return c.JSON(rows)
}

func (s *Server) createSIEMSiteMute(c fiber.Ctx) error {
	if !canManageSIEMMutes(c) {
		return errForbidden()
	}
	id, err := identifier(c)
	if err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	var mute siemSiteMute
	err = db.Transaction(func(tx *gorm.DB) error {
		err := siemMuteTarget(tx, c, id).Select("e.site_id, e.vector, e.destination_ip, e.destination_port").Take(&mute).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return fiber.NewError(404, "Alert not found or ineligible for a site mute.")
		}
		if err != nil {
			return err
		}
		row := map[string]any{
			"site_id": mute.SiteID, "vector": mute.Vector, "destination_ip": mute.DestinationIP,
			"destination_port": mute.DestinationPort, "created_by": principal(c).User.ID,
		}
		if err := tx.Table("go_siem_site_mute").Clauses(clause.OnConflict{DoNothing: true}).Create(row).Error; err != nil {
			return err
		}
		return tx.Table("go_siem_site_mute").
			Where("site_id = ? AND vector = ? AND destination_ip = ? AND destination_port = ?",
				mute.SiteID, mute.Vector, mute.DestinationIP, mute.DestinationPort).
			Take(&mute).Error
	})
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"mute_id": mute.ID})
}

func (s *Server) deleteSIEMSiteMute(c fiber.Ctx) error {
	if !canManageSIEMMutes(c) {
		return errForbidden()
	}
	id, err := identifier(c)
	if err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	result := db.Table("go_siem_site_mute").Where("id = ?", id).
		Where("site_id IN (?)", siemMuteAllowedSites(db, c)).Delete(&siemSiteMute{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return fiber.NewError(404, "Site mute not found.")
	}
	return c.SendStatus(fiber.StatusNoContent)
}
