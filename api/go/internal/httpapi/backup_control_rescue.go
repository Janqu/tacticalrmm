package httpapi

import (
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

// Site recovery tokens let a rescue system read this site's backups. The
// controller issues, expires and checks them; the RMM never stores them.

type backupControlRescueAgent struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type backupControlRescueToken struct {
	ID        string                     `json:"id"`
	Label     string                     `json:"label"`
	Agents    []backupControlRescueAgent `json:"agents"`
	CreatedAt time.Time                  `json:"created_at"`
	ExpiresAt time.Time                  `json:"expires_at"`
	Token     string                     `json:"token,omitempty"`
	URL       string                     `json:"url,omitempty"`
}

func (s *Server) registerBackupControlRescue(app *fiber.App, base string) {
	// Reading every backup of a site needs the same right as restoring one.
	app.Get(base+"recovery-tokens/", s.authenticate, require("can_restore_backups"), s.backupControlRescueList)
	app.Post(base+"recovery-tokens/", s.authenticate, require("can_restore_backups"), s.auditBackupControl("recovery-token-issue"), s.backupControlRescueIssue)
	app.Delete(base+"recovery-tokens/:token_id/", s.authenticate, require("can_restore_backups"), s.auditBackupControl("recovery-token-revoke"), s.backupControlRescueRevoke)
}

func (s *Server) backupControlRescueClient(c fiber.Ctx) (int64, backupControlConnection, *backupControlClient, error) {
	var row backupControlConnection
	site, err := s.backupControlSite(c)
	if err != nil {
		return 0, row, nil, err
	}
	if row, err = s.backupControlLoad(c, site); err != nil {
		return 0, row, nil, err
	}
	client, err := s.backupControlClientFor(row)
	if err != nil {
		return 0, row, nil, err
	}
	client.actor = principal(c).User.Username
	if err = client.identity(c.Context()); err != nil {
		client.client.CloseIdleConnections()
		return 0, row, nil, err
	}
	return site, row, client, nil
}

func (s *Server) backupControlRescueAgents(c fiber.Ctx, site int64) ([]backupControlRescueAgent, error) {
	agents := []backupControlRescueAgent{}
	err := s.DB.WithContext(c.Context()).Table("agents_agent").Select("agent_id AS id,hostname AS name").Where("site_id=?", site).Order("hostname,agent_id").Scan(&agents).Error
	if err != nil {
		return nil, fiber.NewError(503, "Geräteprüfung nicht verfügbar.")
	}
	return agents, nil
}

func (s *Server) backupControlRescueSiteLabel(c fiber.Ctx, site int64) (string, error) {
	var row struct{ Client, Site string }
	if err := s.DB.WithContext(c.Context()).Raw("SELECT c.name AS client,x.name AS site FROM clients_site x JOIN clients_client c ON c.id=x.client_id WHERE x.id=?", site).Scan(&row).Error; err != nil {
		return "", fiber.NewError(503, "Standortprüfung nicht verfügbar.")
	}
	return backupControlRescueText(row.Client + " / " + row.Site), nil
}

// The controller accepts trimmed printable text of at most 120 bytes.
func backupControlRescueText(value string) string {
	value = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == '�' {
			return -1
		}
		return r
	}, strings.ToValidUTF8(value, ""))
	for len(value) > 120 {
		runes := []rune(value)
		value = string(runes[:len(runes)-1])
	}
	return strings.TrimSpace(value)
}

func (s *Server) backupControlRescueIssue(c fiber.Ctx) error {
	site, row, client, err := s.backupControlRescueClient(c)
	if err != nil {
		return err
	}
	defer client.client.CloseIdleConnections()
	// Listing and revoking must work while the connection is disabled.
	if !row.Enabled {
		return backupControlProblem(409, "disabled", "Verbindung ist deaktiviert.")
	}
	agents, err := s.backupControlRescueAgents(c, site)
	if err != nil {
		return err
	}
	if len(agents) == 0 || len(agents) > 300 {
		return fiber.NewError(409, "Der Standort benötigt 1 bis 300 Geräte.")
	}
	for i := range agents {
		agents[i].Name = backupControlRescueText(agents[i].Name)
	}
	label, err := s.backupControlRescueSiteLabel(c, site)
	if err != nil {
		return err
	}
	var out backupControlRescueToken
	if err = client.call(c.Context(), "POST", "/v1/recovery-tokens", "", fiber.Map{"label": label, "agents": agents}, &out); err != nil {
		return err
	}
	if out.Token == "" || !backupControlUUID.MatchString(out.ID) || !out.ExpiresAt.After(time.Now()) {
		return fiber.ErrBadGateway
	}
	out.URL = row.BaseURL
	c.Locals("backup_control_token", out.ID)
	if s.Logger != nil {
		s.Logger.Info("backup recovery token issued", "site_id", site, "token_id", out.ID, "user", principal(c).User.Username, "expires_at", out.ExpiresAt)
	}
	return c.Status(201).JSON(out)
}

func (s *Server) backupControlRescueList(c fiber.Ctx) error {
	_, row, client, err := s.backupControlRescueClient(c)
	if err != nil {
		return err
	}
	defer client.client.CloseIdleConnections()
	out := []backupControlRescueToken{}
	if err = client.call(c.Context(), "GET", "/v1/recovery-tokens", "", nil, &out); err != nil {
		return err
	}
	for i := range out {
		out[i].Token, out[i].URL = "", row.BaseURL
	}
	return c.JSON(out)
}

func (s *Server) backupControlRescueRevoke(c fiber.Ctx) error {
	id := c.Params("token_id")
	if !backupControlUUID.MatchString(id) {
		return fiber.ErrNotFound
	}
	site, _, client, err := s.backupControlRescueClient(c)
	if err != nil {
		return err
	}
	defer client.client.CloseIdleConnections()
	if err = client.call(c.Context(), "DELETE", "/v1/recovery-tokens/"+id, "", nil, nil); err != nil {
		return err
	}
	if s.Logger != nil {
		s.Logger.Info("backup recovery token revoked", "site_id", strconv.FormatInt(site, 10), "token_id", id, "user", principal(c).User.Username)
	}
	return c.SendStatus(204)
}
