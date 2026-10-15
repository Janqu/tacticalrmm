package httpapi

import (
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/amidaware/tacticalrmm/api/go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (s *Server) registerReportWrites(app *fiber.App) {
	const config = "/qdt_reports/configurations/:pk<regex(^[0-9]+$)>/"
	app.Post("/qdt_reports/configurations/", s.authenticate, requireReportWrite, s.saveReportConfiguration)
	app.Get(config, s.authenticate, requireReportRead, s.getReportConfiguration)
	app.Add([]string{fiber.MethodPut, fiber.MethodPatch}, config, s.authenticate, requireReportWrite, s.saveReportConfiguration)
	app.Delete(config, s.authenticate, requireReportWrite, s.deleteReportConfiguration)
	app.Get("/qdt_reports/runs/", s.authenticate, requireReportRead, s.listReportRuns)
	app.Get("/qdt_reports/runs/:pk<regex(^[0-9]+$)>/", s.authenticate, requireReportRead, s.getReportRun)
	app.Get("/qdt_reports/runs/:pk<regex(^[0-9]+$)>/compare/", s.authenticate, requireReportRead, s.compareReportRuns)
}
func requireReportWrite(c fiber.Ctx) error {
	p := principal(c)
	if p.User.IsInstallerUser || p.User.AgentID != nil || !p.Can("can_manage_reports") {
		return errForbidden()
	}
	return c.Next()
}
func validateReportConfiguration(raw json.RawMessage) (map[string]any, error) {
	var input map[string]json.RawMessage
	bad := func(field string) error { return validationError{field: {"Invalid or missing report option."}} }
	if json.Unmarshal(raw, &input) != nil || input == nil {
		return nil, bad("configuration")
	}
	out := map[string]any{"rpo_hours": int64(24), "ram_below_gb": int64(8), "disk_free_below_percent": int64(10), "software_query": "", "monitoring_type": "all", "patch_days": int64(30), "client_id": nil}
	for _, field := range []struct {
		name    string
		choices []string
	}{{"template", []string{"health", "inventory", "patches", "issues", "software", "low_ram", "low_disk", "reboots", "offline", "printers", "backup"}}, {"monitoring_type", []string{"all", "server", "workstation"}}} {
		value, ok := input[field.name]
		if !ok {
			if field.name == "template" {
				return nil, bad(field.name)
			}
			continue
		}
		parsed, errors := choiceField(value, field.choices...)
		if len(errors) > 0 {
			return nil, bad(field.name)
		}
		out[field.name] = parsed
	}
	for _, field := range []struct {
		name string
		max  int64
	}{{"ram_below_gb", 4096}, {"disk_free_below_percent", 100}, {"patch_days", 365}, {"rpo_hours", 8760}, {"site_id", 2147483647}, {"client_id", 2147483647}} {
		raw, ok := input[field.name]
		if !ok {
			continue
		}
		if (field.name == "site_id" || field.name == "client_id") && jsonType(raw) == "NoneType" {
			out[field.name] = nil
			continue
		}
		n, errors := positiveIntegerField(raw)
		if len(errors) > 0 || n < 1 || n > field.max {
			return nil, bad(field.name)
		}
		out[field.name] = n
	}
	if raw, ok := input["software_query"]; ok {
		var value string
		if jsonType(raw) != "str" || json.Unmarshal(raw, &value) != nil {
			return nil, bad("software_query")
		}
		value = strings.TrimSpace(value)
		if utf8.RuneCountInString(value) > 120 || strings.ContainsRune(value, 0) {
			return nil, bad("software_query")
		}
		out["software_query"] = value
	}
	var sections []string
	if json.Unmarshal(input["sections"], &sections) != nil || len(sections) == 0 || len(sections) > 4 {
		return nil, bad("sections")
	}
	for _, section := range sections {
		if section != "summary" && section != "recommendations" && section != "agents" && section != "alerts" {
			return nil, bad("sections")
		}
	}
	out["sections"] = sections
	return out, nil
}
func reportConfigurationScope(db *gorm.DB, c fiber.Ctx, config map[string]any) error {
	if client, ok := config["client_id"].(int64); ok {
		var count int64
		if err := clientSiteScope(db.Table("clients_client x"), c, true, false).Where("x.id=?", client).Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			return errForbidden()
		}
	}
	if site, ok := config["site_id"].(int64); ok {
		var row struct{ ID, ClientID int64 }
		err := clientSiteScope(db.Table("clients_site x"), c, false, false).Select("x.id,x.client_id").Where("x.id=?", site).Take(&row).Error
		if err != nil {
			return lookupError(err, "Site")
		}
		if client, ok := config["client_id"].(int64); ok && client != row.ClientID {
			return validationError{"site_id": {"Site must belong to the selected client."}}
		}
	}
	return nil
}
func reportConfigurationResponse(row reportConfigurationRow) (fiber.Map, error) {
	options, err := reportConfigurationOptions(row.Configuration)
	if err != nil {
		return nil, err
	}
	return fiber.Map{"id": row.ID, "name": row.Name, "configuration": options, "updated_at": datetime(&row.UpdatedAt)}, nil
}
func (s *Server) getReportConfiguration(c fiber.Ctx) error {
	if principal(c).User.AgentID != nil {
		return errForbidden()
	}
	id, err := identifier(c)
	if err != nil {
		return err
	}
	var row reportConfigurationRow
	if err := s.DB.WithContext(c.Context()).Table("qdt_reports_reportconfiguration").Where("id=? AND owner_id=?", id, principal(c).User.ID).Take(&row).Error; err != nil {
		return lookupError(err, "Report configuration")
	}
	out, err := reportConfigurationResponse(row)
	if err != nil {
		return err
	}
	return c.JSON(out)
}
func (s *Server) saveReportConfiguration(c fiber.Ctx) error {
	create := c.Method() == fiber.MethodPost
	var id int64
	var err error
	if !create {
		id, err = identifier(c)
		if err != nil {
			return err
		}
	}
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	var result reportConfigurationRow
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var row reportConfigurationRow
		if !create {
			if err := tx.Table("qdt_reports_reportconfiguration").Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND owner_id=?", id, principal(c).User.ID).Take(&row).Error; err != nil {
				return lookupError(err, "Report configuration")
			}
		}
		name := row.Name
		raw, hasName := input["name"]
		if hasName {
			if jsonType(raw) != "str" || json.Unmarshal(raw, &name) != nil {
				return validationError{"name": {"A name is required."}}
			}
		}
		name = strings.TrimSpace(name)
		if name == "" || utf8.RuneCountInString(name) > 120 || strings.ContainsRune(name, 0) || (!hasName && (create || c.Method() == fiber.MethodPut)) {
			return validationError{"name": {"Use a name of 1 to 120 characters."}}
		}
		configRaw, hasConfig := input["configuration"]
		if !hasConfig {
			if create || c.Method() == fiber.MethodPut {
				return validationError{"configuration": {"This field is required."}}
			}
			configRaw = row.Configuration
		}
		if c.Method() == fiber.MethodPatch && hasConfig {
			var previous, next map[string]json.RawMessage
			if json.Unmarshal(row.Configuration, &previous) != nil || json.Unmarshal(configRaw, &next) != nil || next == nil {
				return validationError{"configuration": {"An object is required."}}
			}
			if previous == nil {
				previous = map[string]json.RawMessage{}
			}
			for k, v := range next {
				previous[k] = v
			}
			configRaw, err = json.Marshal(previous)
			if err != nil {
				return err
			}
		}
		config, err := validateReportConfiguration(configRaw)
		if err != nil {
			return err
		}
		if err := reportConfigurationScope(tx, c, config); err != nil {
			return err
		}
		encoded, err := json.Marshal(config)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		if create {
			if err := tx.Raw("INSERT INTO qdt_reports_reportconfiguration(owner_id,name,configuration,updated_at) VALUES(?,?,?::jsonb,?) RETURNING id", principal(c).User.ID, name, string(encoded), now).Scan(&id).Error; err != nil {
				return err
			}
		} else {
			if err := tx.Exec("UPDATE qdt_reports_reportconfiguration SET name=?,configuration=?::jsonb,updated_at=? WHERE id=?", name, string(encoded), now, id).Error; err != nil {
				return err
			}
		}
		action := "modify"
		if create {
			action = "add"
		}
		if err := audit.Write(tx, audit.Entry{Username: principal(c).User.Username, ObjectType: "reportconfiguration", Action: action, Message: "Report configuration saved", BeforeValue: map[string]any{"id": row.ID, "name": row.Name}, AfterValue: map[string]any{"id": id, "name": name}}); err != nil {
			return err
		}
		result = reportConfigurationRow{ID: id, Name: name, Configuration: encoded, UpdatedAt: now}
		return nil
	})
	if err != nil {
		return err
	}
	out, err := reportConfigurationResponse(result)
	if err != nil {
		return err
	}
	if create {
		c.Status(201)
	}
	return c.JSON(out)
}
func (s *Server) deleteReportConfiguration(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var row reportConfigurationRow
		if err := tx.Table("qdt_reports_reportconfiguration").Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND owner_id=?", id, principal(c).User.ID).Take(&row).Error; err != nil {
			return lookupError(err, "Report configuration")
		}
		if err := tx.Exec("DELETE FROM qdt_reports_reportconfiguration WHERE id=?", id).Error; err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: principal(c).User.Username, ObjectType: "reportconfiguration", Action: "delete", Message: "Report configuration deleted", BeforeValue: map[string]any{"id": id, "name": row.Name}})
	})
	if err != nil {
		return err
	}
	return c.SendStatus(204)
}
