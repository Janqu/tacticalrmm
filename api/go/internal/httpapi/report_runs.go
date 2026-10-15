package httpapi

import (
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

type reportRunRow struct {
	ID            int64           `json:"id"`
	Name          string          `json:"name"`
	ClientName    string          `json:"client_name"`
	Configuration json.RawMessage `json:"configuration"`
	CreatedAt     time.Time       `json:"created_at"`
	ClientID      int64           `json:"-"`
	SiteIDs       json.RawMessage `json:"-"`
	Snapshot      json.RawMessage `json:"snapshot,omitempty"`
}

func (s *Server) reportRunQuery(c fiber.Ctx) *gorm.DB {
	db := s.DB.WithContext(c.Context())
	p := principal(c)
	query := db.Table("qdt_reports_reportrun r").Where("r.owner_id=?", p.User.ID)
	if p.User.IsInstallerUser || p.User.AgentID != nil {
		return query.Where("FALSE")
	}
	if p.User.IsSuperuser || (p.Role != nil && p.Role.IsSuperuser) {
		return query
	}
	if p.Role == nil {
		return query.Where("FALSE")
	}
	// Snapshot authorization is all-or-nothing: every original site must remain visible.
	clients := clientSiteScope(db.Table("clients_client x"), c, true, false).Select("x.id")
	sites := clientSiteScope(db.Table("clients_site x"), c, false, false).Select("COALESCE(jsonb_agg(x.id),'[]'::jsonb)")
	unrestricted := `NOT EXISTS(SELECT 1 FROM accounts_role_can_view_clients WHERE role_id=?) AND NOT EXISTS(SELECT 1 FROM accounts_role_can_view_sites WHERE role_id=?)`
	return query.Where("("+unrestricted+") OR (r.client_id IN (?) AND r.site_ids <@ (?))", p.Role.ID, p.Role.ID, clients, sites)
}
func reportRunResponse(row reportRunRow, detail bool) fiber.Map {
	out := fiber.Map{"id": row.ID, "name": row.Name, "client_name": row.ClientName, "configuration": row.Configuration, "created_at": datetime(&row.CreatedAt)}
	if detail {
		out["snapshot"] = row.Snapshot
	}
	return out
}
func (s *Server) listReportRuns(c fiber.Ctx) error {
	query := s.reportRunQuery(c)
	var count int64
	if err := query.Count(&count).Error; err != nil {
		return err
	}
	pages := max(int64(1), (count+24)/25)
	page, err := pageNumber(c, pages)
	if err != nil {
		return err
	}
	rows := []reportRunRow{}
	if err := query.Select("r.id,r.name,r.client_name,r.configuration,r.created_at").Order("r.created_at DESC,r.id DESC").Limit(25).Offset(int((page - 1) * 25)).Find(&rows).Error; err != nil {
		return err
	}
	out := []fiber.Map{}
	for _, row := range rows {
		out = append(out, reportRunResponse(row, false))
	}
	var next, previous any
	if page < pages {
		next = pageLink(c, page+1)
	}
	if page > 1 {
		previous = pageLink(c, page-1)
	}
	return c.JSON(fiber.Map{"count": count, "next": next, "previous": previous, "results": out})
}
func (s *Server) loadReportRun(c fiber.Ctx, id int64) (reportRunRow, error) {
	var row reportRunRow
	err := s.reportRunQuery(c).Where("r.id=?", id).Take(&row).Error
	return row, lookupError(err, "Report run")
}
func (s *Server) getReportRun(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	row, err := s.loadReportRun(c, id)
	if err != nil {
		return err
	}
	return c.JSON(reportRunResponse(row, true))
}
func (s *Server) compareReportRuns(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	base, err := strconv.ParseInt(c.Query("baseline_id"), 10, 64)
	if err != nil || base < 1 {
		return validationError{"baseline_id": {"A positive report ID is required."}}
	}
	current, err := s.loadReportRun(c, id)
	if err != nil {
		return err
	}
	baseline, err := s.loadReportRun(c, base)
	if err != nil {
		return err
	}
	out, err := compareReportRunRows(current, baseline)
	if err != nil {
		return err
	}
	return c.JSON(out)
}
func compareReportRunRows(current, baseline reportRunRow) (fiber.Map, error) {
	var currentConfig, baseConfig map[string]any
	var currentSites, baseSites []int64
	for _, pair := range []struct {
		raw    []byte
		target any
	}{{current.Configuration, &currentConfig}, {baseline.Configuration, &baseConfig}, {current.SiteIDs, &currentSites}, {baseline.SiteIDs, &baseSites}} {
		if err := json.Unmarshal(pair.raw, pair.target); err != nil {
			return nil, err
		}
	}
	slices.Sort(currentSites)
	slices.Sort(baseSites)
	mismatch := current.ClientID != baseline.ClientID || !slices.Equal(currentSites, baseSites)
	keys := []string{"monitoring_type", "patch_days", "template"}
	switch currentConfig["template"] {
	case "inventory":
		keys = append(keys, "ram_below_gb", "disk_free_below_percent")
	case "low_ram":
		keys = append(keys, "ram_below_gb")
	case "low_disk":
		keys = append(keys, "disk_free_below_percent")
	case "software":
		keys = append(keys, "software_query")
	case "backup":
		keys = append(keys, "rpo_hours")
	}
	for _, key := range keys {
		if !reflect.DeepEqual(currentConfig[key], baseConfig[key]) {
			mismatch = true
		}
	}
	if mismatch {
		return nil, fiber.NewError(400, "Reports must have the same client, site scope, template, device type and matching topic filters.")
	}
	if !baseline.CreatedAt.Before(current.CreatedAt) {
		return nil, fiber.NewError(400, "The baseline must be older than the selected report.")
	}
	var now, old map[string]json.RawMessage
	if err := json.Unmarshal(current.Snapshot, &now); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(baseline.Snapshot, &old); err != nil {
		return nil, err
	}
	metricKeys := []string{"total_agents", "online", "offline", "overdue", "patches_pending", "patches_missing", "patches_installed_recently", "checks_failing", "open_alerts", "needs_reboot"}
	var topic struct {
		Metrics []struct {
			Key string `json:"key"`
		} `json:"metrics"`
	}
	if raw, ok := now["topic"]; ok && string(raw) != "null" {
		if err := json.Unmarshal(raw, &topic); err != nil {
			return nil, err
		}
		metricKeys = []string{}
		for _, metric := range topic.Metrics {
			metricKeys = append(metricKeys, metric.Key)
		}
	}
	var before, after map[string]any
	if err := json.Unmarshal(old["summary"], &before); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(now["summary"], &after); err != nil {
		return nil, err
	}
	metrics := []fiber.Map{}
	for _, key := range metricKeys {
		a, aok := before[key].(float64)
		b, bok := after[key].(float64)
		if aok && bok {
			metrics = append(metrics, fiber.Map{"key": key, "before": a, "after": b, "delta": b - a})
		}
	}
	collection, identifier := "agents", "agent_id"
	if currentConfig["template"] == "printers" {
		collection, identifier = "devices", "device_id"
	}
	ids := func(snapshot map[string]json.RawMessage) (map[string]bool, error) {
		out := map[string]bool{}
		raw, ok := snapshot[collection]
		if !ok {
			return out, nil
		}
		var rows []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &rows); err != nil {
			return nil, err
		}
		for _, row := range rows {
			if id, ok := row[identifier]; ok {
				out[string(id)] = true
			}
		}
		return out, nil
	}
	oldIDs, err := ids(old)
	if err != nil {
		return nil, err
	}
	newIDs, err := ids(now)
	if err != nil {
		return nil, err
	}
	added, removed := 0, 0
	for id := range newIDs {
		if !oldIDs[id] {
			added++
		}
	}
	for id := range oldIDs {
		if !newIDs[id] {
			removed++
		}
	}
	return fiber.Map{"baseline": reportRunResponse(baseline, false), "current": reportRunResponse(current, false), "metrics": metrics, "devices_added": added, "devices_removed": removed}, nil
}
