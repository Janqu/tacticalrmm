package httpapi

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func (s *Server) registerClientDeployments(app *fiber.App) {
	// DeploymentPerms: GET lists; every other method (HEAD included) manages.
	app.Add([]string{fiber.MethodGet, fiber.MethodHead}, "/clients/deployments/", s.authenticate, requireRead("can_list_deployments", "can_manage_deployments"), s.listDeployments)
	app.Post("/clients/deployments/", s.authenticate, require("can_manage_deployments"), s.addDeployment)
	app.Delete("/clients/deployments/:pk<regex(^[0-9]+$)>/", s.authenticate, require("can_manage_deployments"), s.deleteDeployment)
	app.Get("/clients/:uid/deploy/", s.generateDeploymentAgent)
}

type deploymentRow struct {
	ID           int64           `json:"id"`
	UID          string          `json:"uid"`
	ClientID     int64           `json:"client_id"`
	SiteID       int64           `json:"site_id"`
	ClientName   string          `json:"client_name"`
	SiteName     string          `json:"site_name"`
	MonType      string          `json:"mon_type"`
	Goarch       string          `json:"goarch"`
	Expiry       *time.Time      `json:"-"`
	ExpiryOut    *string         `gorm:"-" json:"expiry"`
	InstallFlags *string         `json:"-"`
	FlagsOut     json.RawMessage `gorm:"-" json:"install_flags"`
	Created      *time.Time      `json:"-"`
	CreatedOut   *string         `gorm:"-" json:"created"`
}

// listDeployments is DeploymentSerializer over Deployment.filter_by_role.
func (s *Server) listDeployments(c fiber.Ctx) error {
	q := s.DB.WithContext(c.Context()).Table("clients_deployment d").
		Joins("JOIN clients_site s ON s.id = d.site_id").
		Joins("JOIN clients_client cl ON cl.id = s.client_id").
		Select("d.id, d.uid::text AS uid, s.client_id, d.site_id, cl.name AS client_name, s.name AS site_name, d.mon_type, d.goarch, d.expiry, d.install_flags::text AS install_flags, d.created")
	if p := principal(c); !p.User.IsSuperuser && (p.Role == nil || !p.Role.IsSuperuser) {
		if p.Role == nil {
			q = q.Where("FALSE")
		} else {
			clients := "SELECT client_id FROM accounts_role_can_view_clients WHERE role_id = ?"
			sites := "SELECT site_id FROM accounts_role_can_view_sites WHERE role_id = ?"
			q = q.Where("(NOT EXISTS ("+clients+") AND NOT EXISTS ("+sites+")) OR s.client_id IN ("+clients+") OR d.site_id IN ("+sites+")",
				p.Role.ID, p.Role.ID, p.Role.ID, p.Role.ID)
		}
	}
	rows := []deploymentRow{}
	if err := q.Order("d.id").Scan(&rows).Error; err != nil {
		return err
	}
	for i := range rows {
		r := &rows[i]
		r.ExpiryOut, r.CreatedOut, r.FlagsOut = datetime(r.Expiry), datetime(r.Created), json.RawMessage("null")
		if r.InstallFlags != nil {
			r.FlagsOut = json.RawMessage(*r.InstallFlags)
		}
	}
	return c.JSON(rows)
}

// parseDeploymentExpiry is strptime(value, "%Y-%m-%dT%H:%M:%S%z").
func parseDeploymentExpiry(raw json.RawMessage) (time.Time, bool) {
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return time.Time{}, false
	}
	for _, layout := range []string{"2006-01-02T15:04:05-0700", "2006-01-02T15:04:05Z07:00"} {
		if t, err := time.Parse(layout, value); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

// addDeployment is AgentDeployment.post. Django raises 500s on missing keys
// and stores arbitrary type/arch strings; Go rejects both with 400.
func (s *Server) addDeployment(c fiber.Ctx) error {
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	errs := validationError{}
	for _, key := range []string{"site", "expires", "agenttype", "goarch", "power", "ping", "rdp"} {
		if _, ok := input[key]; !ok {
			errs[key] = []string{"This field is required."}
		}
	}
	if len(errs) > 0 {
		return errs
	}
	siteID, msgs := relatedID(input["site"])
	if len(msgs) > 0 {
		return validationError{"site": msgs}
	}
	db := s.DB.WithContext(c.Context())
	if _, err := loadOrg(db, true, siteID, false); err != nil {
		return err
	}
	if err := hasPermOnObject(db, c, true, siteID); err != nil {
		return err
	}
	expires, ok := parseDeploymentExpiry(input["expires"])
	if !ok {
		return c.Status(400).JSON("expire date is invalid")
	}
	monType, msgs := choiceField(input["agenttype"], "server", "workstation")
	if len(msgs) > 0 {
		return validationError{"agenttype": msgs}
	}
	goarch, msgs := choiceField(input["goarch"], "amd64", "386", "arm64", "arm")
	if len(msgs) > 0 {
		return validationError{"goarch": msgs}
	}
	flags, err := json.Marshal(map[string]json.RawMessage{"power": input["power"], "ping": input["ping"], "rdp": input["rdp"]})
	if err != nil {
		return err
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		var installer []int64
		if err := tx.Raw("SELECT id FROM accounts_user WHERE is_installer_user ORDER BY id LIMIT 1").Scan(&installer).Error; err != nil {
			return err
		}
		if len(installer) == 0 {
			return notifyError("No installer user is configured.")
		}
		// Knox AuthToken.objects.create, as in login.go.
		var raw [32]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return err
		}
		token := hex.EncodeToString(raw[:])
		digest, err := accounts.TokenDigest(token)
		if err != nil {
			return err
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		expiry := expires.Truncate(time.Microsecond)
		if err := tx.Create(&accounts.Token{Digest: digest, TokenKey: token[:8], UserID: installer[0], Created: now, Expiry: &expiry}).Error; err != nil {
			return err
		}
		return tx.Exec(`INSERT INTO clients_deployment (uid, site_id, mon_type, goarch, expiry, created, auth_token_id, token_key, install_flags)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?::jsonb)`, uuid.New().String(), siteID, monType, goarch, expiry, now, digest, token, string(flags)).Error
	})
	if err != nil {
		return writeError(c, err)
	}
	return c.JSON("The deployment was added successfully")
}

// deleteDeployment is AgentDeployment.delete, removing its Knox token too.
func (s *Server) deleteDeployment(c fiber.Ctx) error {
	pk, err := identifier(c)
	if err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	var d struct {
		SiteID      int64
		AuthTokenID string
	}
	if err := db.Table("clients_deployment").Select("site_id, auth_token_id").Where("id = ?", pk).Take(&d).Error; err != nil {
		return lookupError(err, "Deployment")
	}
	if err := hasPermOnObject(db, c, true, d.SiteID); err != nil {
		return err
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		// Knox's CASCADE also removes other deployments sharing this token.
		if err := tx.Exec("DELETE FROM clients_deployment WHERE id = ? OR auth_token_id = ?", pk, d.AuthTokenID).Error; err != nil {
			return err
		}
		return tx.Exec("DELETE FROM knox_authtoken WHERE digest = ?", d.AuthTokenID).Error
	})
	if err != nil {
		return err
	}
	return c.JSON("The deployment was deleted")
}

// pythonUUID accepts what uuid.UUID(str) accepts and returns the canonical form.
func pythonUUID(value string) (string, bool) {
	value = strings.ReplaceAll(strings.ReplaceAll(value, "urn:", ""), "uuid:", "")
	value = strings.ReplaceAll(strings.Trim(value, "{}"), "-", "")
	if len(value) != 32 {
		return "", false
	}
	id, err := uuid.Parse(value)
	return id.String(), err == nil
}

// generateDeploymentAgent is GenerateAgent (AllowAny: the link is the secret).
// Django wraps the agent through the external EXE_GEN_URL service with a
// code-signing token; that service is not available natively, so a valid link
// fails explicitly after the same lookup instead of returning an installer.
func (s *Server) generateDeploymentAgent(c fiber.Ctx) error {
	raw, err := url.PathUnescape(c.Params("uid"))
	uid, ok := pythonUUID(raw)
	if err != nil || !ok {
		return c.Status(400).JSON("invalid")
	}
	var found int64
	if err := s.DB.WithContext(c.Context()).Table("clients_deployment").Where("uid = ?", uid).Count(&found).Error; err != nil {
		return err
	}
	if found == 0 {
		return lookupError(gorm.ErrRecordNotFound, "Deployment")
	}
	return fiber.NewError(501, "Wrapped EXE installers are not available; use the standard agent or a script.")
}
