package httpapi

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/amidaware/tacticalrmm/api/go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Archive rows remain bounded even when a customer's live report grows large.
const reportSnapshotMaxBytes = 8 * 1024 * 1024

func (s *Server) registerReportArchive(app *fiber.App) {
	app.Post("/qdt_reports/runs/", s.authenticate, requireReportWrite, s.createReportArchive)
	app.Delete("/qdt_reports/runs/:pk<regex(^[0-9]+$)>/", s.authenticate, requireReportWrite, s.deleteReportArchive)
}

func (s *Server) createReportArchive(c fiber.Ctx) error {
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	var name string
	if jsonType(input["name"]) != "str" || json.Unmarshal(input["name"], &name) != nil {
		return validationError{"name": {"A name is required."}}
	}
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 120 || strings.ContainsRune(name, 0) {
		return validationError{"name": {"Use a name of 1 to 120 characters."}}
	}
	config, err := validateReportConfiguration(input["configuration"])
	if err != nil {
		return err
	}
	clientID, ok := config["client_id"].(int64)
	if !ok {
		return validationError{"configuration": {"A client is required to archive a report."}}
	}
	var row reportRunRow
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		report, err := buildHealthSnapshot(tx, c, clientID, fiber.Map(config))
		if err != nil {
			return err
		}
		snapshot, err := encodeReportSnapshot(report)
		if err != nil {
			return err
		}
		sites, ok := report["site_scope"].([]reportSiteOption)
		if !ok {
			return fmt.Errorf("invalid generated report site scope")
		}
		siteIDs := make([]int64, 0, len(sites))
		for _, site := range sites {
			siteIDs = append(siteIDs, site.ID)
		}
		client, ok := report["client"].(reportSiteOption)
		if !ok {
			return fmt.Errorf("invalid generated report client")
		}
		scope, err := json.Marshal(siteIDs)
		if err != nil {
			return err
		}
		configuration, err := json.Marshal(config)
		if err != nil {
			return err
		}
		row = reportRunRow{Name: name, ClientID: clientID, ClientName: client.Name, Configuration: configuration, SiteIDs: scope, Snapshot: snapshot, CreatedAt: time.Now().UTC()}
		if err := tx.Raw(`INSERT INTO qdt_reports_reportrun(owner_id,client_id,name,client_name,configuration,site_ids,snapshot,created_at)
   VALUES(?,?,?,?,?::jsonb,?::jsonb,?::jsonb,?) RETURNING id`, principal(c).User.ID, clientID, name, client.Name, string(configuration), string(scope), string(snapshot), row.CreatedAt).Scan(&row.ID).Error; err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: principal(c).User.Username, ObjectType: "report", Action: "create", Message: fmt.Sprintf("Report archive %d created", row.ID), AfterValue: map[string]any{"id": row.ID, "name": name, "client_id": clientID, "site_ids": siteIDs, "configuration": config}})
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return err
	}
	c.Set("Cache-Control", "no-store")
	return c.Status(201).JSON(reportRunResponse(row, true))
}

func (s *Server) deleteReportArchive(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		scoped := *s
		scoped.DB = tx
		var row reportRunRow
		if err := scoped.reportRunQuery(c).Clauses(clause.Locking{Strength: "UPDATE"}).Where("r.id=?", id).Select("r.id,r.name,r.client_name,r.client_id,r.site_ids,r.configuration,r.created_at").Take(&row).Error; err != nil {
			return lookupError(err, "Report run")
		}
		if err := tx.Table("qdt_reports_reportrun").Where("id=? AND owner_id=?", id, principal(c).User.ID).Delete(&struct{}{}).Error; err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: principal(c).User.Username, ObjectType: "report", Action: "delete", Message: fmt.Sprintf("Report archive %d deleted", id), BeforeValue: map[string]any{"id": id, "name": row.Name, "client_id": row.ClientID, "site_ids": row.SiteIDs, "configuration": row.Configuration}})
	})
	if err != nil {
		return err
	}
	c.Set("Cache-Control", "no-store")
	return c.SendStatus(204)
}

func encodeReportSnapshot(report fiber.Map) ([]byte, error) {
	snapshot, err := json.Marshal(report)
	if err != nil {
		return nil, err
	}
	if len(snapshot) > reportSnapshotMaxBytes {
		return nil, fiber.NewError(413, "The report snapshot exceeds 8 MiB; select a smaller site scope.")
	}
	return snapshot, nil
}
