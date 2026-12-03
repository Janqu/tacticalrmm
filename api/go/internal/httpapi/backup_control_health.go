package httpapi

import (
	"context"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
)

type backupControlAlert struct {
	Kind        string    `json:"kind"`
	ProfileID   string    `json:"profile_id"`
	ProfileName string    `json:"profile_name"`
	AgentID     string    `json:"agent_id"`
	RunID       int64     `json:"run_id,omitempty"`
	Since       time.Time `json:"since"`
}

type backupControlFleetSite struct {
	SiteID    int64                  `json:"site_id"`
	CanManage bool                   `json:"can_manage"`
	State     string                 `json:"state"` // ok, disabled or error
	Profiles  []backupControlProfile `json:"profiles"`
	Runs      []backupControlRun     `json:"runs"`
	Alerts    []backupControlAlert   `json:"alerts"`
}

type backupControlEvidence struct {
	RunID       int64     `json:"run_id"`
	SourceRunID int64     `json:"source_run_id,omitempty"`
	Status      string    `json:"status"`
	FinishedAt  time.Time `json:"finished_at"`
}

type backupControlRecoveryStatus struct {
	ProfileID            string                 `json:"profile_id"`
	LastBackup           *backupControlEvidence `json:"last_backup"`
	LastVerified         *backupControlEvidence `json:"last_verified"`
	LastRestored         *backupControlEvidence `json:"last_restored"`
	LatestBackupVerified bool                   `json:"latest_backup_verified"`
	LastFailedRecovery   *backupControlEvidence `json:"last_failed_recovery"`
}

type backupControlVerifyPolicy struct {
	ProfileID       string `json:"profile_id"`
	IntervalSeconds int64  `json:"interval_seconds"`
	Enabled         bool   `json:"enabled"`
}

func (s *Server) registerBackupControlHealth(app *fiber.App, base string) {
	app.Get("/qdt_backup/control/fleet/", s.authenticate, backupControlReadPermission, s.backupControlFleet)
	app.Get(base+"profiles/:profile_id/recovery-status/", s.authenticate, backupControlReadPermission, s.backupControlRecoveryStatus)
	app.Get(base+"profiles/:profile_id/verify-policy/", s.authenticate, backupControlReadPermission, s.backupControlVerifyPolicy)
	app.Put(base+"profiles/:profile_id/verify-policy/", s.authenticate, require("can_manage_sites"), s.auditBackupControl("verify-policy"), s.backupControlVerifyPolicy)
	app.Get(base+"profiles/:profile_id/retention/", s.authenticate, backupControlReadPermission, s.backupControlRetention)
	app.Put(base+"profiles/:profile_id/retention/", s.authenticate, require("can_manage_sites"), s.auditBackupControl("retention"), s.backupControlRetention)
}

type backupControlRetention struct {
	ProfileID string `json:"profile_id,omitempty"`
	Mode      string `json:"mode"`
	Days      int    `json:"days"`
	Versions  int    `json:"versions"`
}

func (s *Server) backupControlRetention(c fiber.Ctx) error {
	var body any
	if c.Method() == fiber.MethodPut {
		input := new(backupControlRetention)
		if err := backupControlDecode(c, input); err != nil {
			return err
		}
		if input.ProfileID != "" {
			return fiber.ErrBadRequest
		}
		body = input
	}
	client, id, err := s.backupControlSiteProfile(c)
	if err != nil {
		return err
	}
	defer client.client.CloseIdleConnections()
	var out backupControlRetention
	if err = client.call(c.Context(), c.Method(), "/v1/profiles/"+id+"/retention", "", body, &out); err != nil {
		return err
	}
	if out.ProfileID != id {
		return fiber.ErrBadGateway
	}
	return c.JSON(out)
}

// backupControlFleet answers for all visible sites at once. One unreachable
// controller never hides the others.
func (s *Server) backupControlFleet(c fiber.Ctx) error {
	attachmentHeaders(c)
	rows := []backupControlConnection{}
	sites := clientSiteScope(s.DB.WithContext(c.Context()).Table("clients_site x"), c, false, false).Select("x.id")
	if err := s.attachmentDB(c).Table("qdt_backup_control_connection").Where("site_id IN (?)", sites).Order("site_id").Find(&rows).Error; err != nil {
		return fiber.NewError(503, "Verbindungen nicht verfügbar.")
	}
	var agents []struct {
		AgentID string
		SiteID  int64
	}
	if err := s.DB.WithContext(c.Context()).Table("agents_agent").Select("agent_id,site_id").Where("site_id IN (?)", sites).Find(&agents).Error; err != nil {
		return fiber.NewError(503, "Geräteprüfung nicht verfügbar.")
	}
	allowed := map[int64]map[string]bool{}
	for _, a := range agents {
		if allowed[a.SiteID] == nil {
			allowed[a.SiteID] = map[string]bool{}
		}
		allowed[a.SiteID][a.AgentID] = true
	}
	ctx, cancel := context.WithTimeout(c.Context(), 20*time.Second)
	defer cancel()
	out := make([]backupControlFleetSite, len(rows))
	slots := make(chan struct{}, 16)
	var work sync.WaitGroup
	for i, row := range rows {
		out[i] = backupControlFleetSite{SiteID: row.SiteID, CanManage: principal(c).Can("can_manage_sites"), State: "disabled", Profiles: []backupControlProfile{}, Runs: []backupControlRun{}, Alerts: []backupControlAlert{}}
		if !row.Enabled {
			continue
		}
		work.Add(1)
		go func() {
			defer work.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			client, err := s.backupControlClientFor(row)
			if err == nil {
				defer client.client.CloseIdleConnections()
				err = backupControlFleetLoad(ctx, client, allowed[row.SiteID], &out[i])
			}
			if err != nil {
				out[i].State = "error"
				if s.Logger != nil {
					s.Logger.Warn("backup controller unavailable", "site_id", row.SiteID, "error", err)
				}
			}
		}()
	}
	work.Wait()
	return c.JSON(out)
}

func backupControlFleetLoad(ctx context.Context, client *backupControlClient, allowed map[string]bool, out *backupControlFleetSite) error {
	if err := client.identity(ctx); err != nil {
		return err
	}
	var profiles []backupControlProfile
	var runs []backupControlRun
	var alerts []backupControlAlert
	for path, target := range map[string]any{"profiles": &profiles, "runs": &runs, "alerts": &alerts} {
		if err := client.call(ctx, "GET", "/v1/"+path, "", nil, target); err != nil {
			return err
		}
	}
	own := map[string]backupControlProfile{}
	for _, p := range profiles {
		if allowed[p.AgentID] {
			own[p.ID] = p
			p.fillOptions()
			out.Profiles = append(out.Profiles, p)
		}
	}
	for _, r := range runs {
		if backupControlRunAllowed(r, allowed) {
			out.Runs = append(out.Runs, r)
		}
	}
	for _, a := range alerts {
		if p, ok := own[a.ProfileID]; ok {
			a.ProfileName, a.AgentID = p.Name, p.AgentID
			out.Alerts = append(out.Alerts, a)
		}
	}
	out.State = "ok"
	return nil
}

// backupControlSiteProfile admits only profiles of this site's devices.
func (s *Server) backupControlSiteProfile(c fiber.Ctx) (*backupControlClient, string, error) {
	id := c.Params("profile_id")
	if !backupControlUUID.MatchString(id) {
		return nil, "", fiber.ErrNotFound
	}
	site, row, client, err := s.backupControlRescueClient(c)
	if err != nil {
		return nil, "", err
	}
	if !row.Enabled {
		client.client.CloseIdleConnections()
		return nil, "", backupControlProblem(409, "disabled", "Verbindung ist deaktiviert.")
	}
	var profile backupControlProfile
	var n int64
	if err = client.call(c.Context(), "GET", "/v1/profiles/"+id, "", nil, &profile); err == nil {
		if s.DB.WithContext(c.Context()).Table("agents_agent").Where("site_id=? AND agent_id=?", site, profile.AgentID).Count(&n).Error != nil {
			err = fiber.ErrServiceUnavailable
		} else if n != 1 || profile.ID != id {
			err = fiber.ErrNotFound
		}
	}
	if err != nil {
		client.client.CloseIdleConnections()
		return nil, "", err
	}
	return client, id, nil
}

func (s *Server) backupControlRecoveryStatus(c fiber.Ctx) error {
	client, id, err := s.backupControlSiteProfile(c)
	if err != nil {
		return err
	}
	defer client.client.CloseIdleConnections()
	var out backupControlRecoveryStatus
	if err = client.call(c.Context(), "GET", "/v1/profiles/"+id+"/recovery-status", "", nil, &out); err != nil {
		return err
	}
	if out.ProfileID != id {
		return fiber.ErrBadGateway
	}
	return c.JSON(out)
}

func (s *Server) backupControlVerifyPolicy(c fiber.Ctx) error {
	var input *backupControlVerifyInput
	if c.Method() == fiber.MethodPut {
		input = new(backupControlVerifyInput)
		if err := backupControlDecode(c, input); err != nil {
			return err
		}
		if input.Enabled == nil || input.IntervalSeconds < 86400 || input.IntervalSeconds > 31536000 {
			return fiber.NewError(400, "Prüfabstand von 1 bis 365 Tagen erforderlich.")
		}
	}
	client, id, err := s.backupControlSiteProfile(c)
	if err != nil {
		return err
	}
	defer client.client.CloseIdleConnections()
	var out backupControlVerifyPolicy
	var body any
	if input != nil {
		body = input
	}
	if err = client.call(c.Context(), c.Method(), "/v1/profiles/"+id+"/verify-policy", "", body, &out); err != nil {
		return err
	}
	if out.ProfileID != id {
		return fiber.ErrBadGateway
	}
	return c.JSON(out)
}

type backupControlVerifyInput struct {
	IntervalSeconds int64 `json:"interval_seconds"`
	Enabled         *bool `json:"enabled"`
}
