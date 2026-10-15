package httpapi

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type MDMDevice struct {
	ID                          int64      `json:"id"`
	SiteID                      int64      `json:"site_id"`
	Platform                    string     `json:"platform"`
	Name                        string     `json:"name"`
	SerialNumber                string     `json:"serial_number"`
	ModelName                   string     `json:"model_name"`
	AssignedTo                  string     `json:"assigned_to"`
	State                       string     `json:"state"`
	Version                     int64      `json:"version"`
	CreatedAt                   time.Time  `json:"created_at"`
	UpdatedAt                   time.Time  `json:"updated_at"`
	AndroidEnterprise           string     `json:"android_enterprise"`
	AndroidPolicy               string     `json:"android_policy"`
	EnrollmentNonce             string     `json:"-"`
	EnrollmentName              string     `json:"-"`
	EnrollmentExpiresAt         *time.Time `json:"enrollment_expires_at"`
	EnrollmentRevokeRequestedAt *time.Time `json:"enrollment_revoke_requested_at"`
	EnrollmentRevokedAt         *time.Time `json:"enrollment_revoked_at"`
	AndroidDeviceName           string     `json:"android_device_name"`
	ProviderState               string     `json:"provider_state"`
	AppliedState                string     `json:"applied_state"`
	AppliedPolicy               string     `json:"applied_policy"`
	PolicyCompliant             *bool      `json:"policy_compliant"`
	ReportedSerial              string     `json:"reported_serial"`
	ReportedModel               string     `json:"reported_model"`
	OSVersion                   string     `json:"os_version"`
	LastSeen                    *time.Time `json:"last_seen"`
	SyncedAt                    *time.Time `json:"synced_at"`
}

func (MDMDevice) TableName() string { return "qdt_mdm_device" }

type mdmDeviceView struct {
	MDMDevice
	ClientID   int64  `json:"client_id"`
	ClientName string `json:"client_name"`
	SiteName   string `json:"site_name"`
}

func mdmReadPermission(c fiber.Ctx) error {
	p := principal(c)
	if p.User.IsInstallerUser || p.User.AgentID != nil || (!p.Can("can_view_mdm") && !p.Can("can_manage_mdm")) {
		return errForbidden()
	}
	return c.Next()
}

func mdmWritePermission(c fiber.Ctx) error {
	p := principal(c)
	if p.User.IsInstallerUser || p.User.AgentID != nil || !p.Can("can_manage_mdm") {
		return errForbidden()
	}
	return c.Next()
}

func (s *Server) registerMDM(app *fiber.App) {
	app.Get("/mdm/android/setup/", s.tokenAuthentication, mdmWritePermission, s.mdmAndroidSetup)
	app.Post("/mdm/android/setup/", s.tokenAuthentication, mdmWritePermission, s.mdmAndroidSetup)
	app.Get("/mdm/android/enterprises/", s.tokenAuthentication, mdmWritePermission, s.mdmAndroidChoices)
	app.Get("/mdm/android/policies/", s.tokenAuthentication, mdmWritePermission, s.mdmAndroidChoices)
	app.Get("/mdm/options/", s.authenticate, mdmReadPermission, s.mdmOptions)
	app.Get("/mdm/devices/", s.authenticate, mdmReadPermission, s.mdmDevices)
	app.Get("/mdm/events/", s.authenticate, mdmReadPermission, s.mdmEvents)
	app.Post("/mdm/devices/", s.authenticate, mdmWritePermission, s.mdmSaveDevice)
	app.Put("/mdm/devices/:pk<regex(^[0-9]+$)>/", s.authenticate, mdmWritePermission, s.mdmSaveDevice)
	app.Delete("/mdm/devices/:pk<regex(^[0-9]+$)>/", s.authenticate, mdmWritePermission, s.mdmDeleteDevice)
	app.Post("/mdm/android/connections/", s.authenticate, mdmWritePermission, s.mdmConnectAndroid)
	app.Post("/mdm/devices/:pk<regex(^[0-9]+$)>/enroll/", s.authenticate, mdmWritePermission, s.mdmEnrollAndroid)
	app.Post("/mdm/devices/:pk<regex(^[0-9]+$)>/sync/", s.authenticate, mdmWritePermission, s.mdmSyncAndroid)
	app.Post("/mdm/devices/:pk<regex(^[0-9]+$)>/revoke-enrollment/", s.authenticate, mdmWritePermission, s.mdmRevokeAndroidEnrollment)
}

func mdmSiteIDs(db *gorm.DB, c fiber.Ctx) *gorm.DB {
	return clientSiteScope(db.Table("clients_site x"), c, false, false).Select("x.id")
}

func (s *Server) mdmOptions(c fiber.Ctx) error {
	var sites = []struct {
		ID         int64  `json:"id"`
		Name       string `json:"name"`
		ClientID   int64  `json:"client_id"`
		ClientName string `json:"client_name"`
	}{}
	db := s.DB.WithContext(c.Context())
	err := db.Table("clients_site x").Joins("JOIN clients_client cl ON cl.id=x.client_id").
		Where("x.id IN (?)", mdmSiteIDs(db, c)).Select("x.id,x.name,x.client_id,cl.name AS client_name").
		Order("cl.name,x.name,x.id").Find(&sites).Error
	if err != nil {
		return err
	}
	connections := []androidConnection{}
	if err := db.Where("client_id IN (?)", clientSiteScope(db.Table("clients_site x"), c, false, false).Select("x.client_id")).Find(&connections).Error; err != nil {
		return err
	}
	return c.JSON(fiber.Map{"sites": sites, "can_manage": principal(c).Can("can_manage_mdm"),
		"android_configured": s.androidClient() != nil, "can_configure_android": mdmAdministrator(c),
		"android_connections": connections, "platforms": []string{"android", "ios", "ipados"}})
}

// Filter values only narrow the permission scope. All supplied filters apply.
// deviceColumn is an internal SQL expression, never request input.
func mdmFilters(query *gorm.DB, c fiber.Ctx, deviceColumn string) (*gorm.DB, error) {
	for _, field := range []string{"site", "client", "device"} {
		if raw := c.Query(field); raw != "" {
			id, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || id <= 0 {
				return nil, validationError{field: {"Eine positive ID ist erforderlich."}}
			}
			column := "x.id"
			if field == "client" {
				column = "x.client_id"
			} else if field == "device" {
				column = deviceColumn
			}
			query = query.Where(column+" = ?", id)
		}
	}
	return query, nil
}

func mdmPage(c fiber.Ctx) (int, error) {
	page, err := strconv.Atoi(c.Query("page", "1"))
	if err != nil || page < 1 || page > 1_000_000 {
		return 0, validationError{"page": {"Ungültige Seite."}}
	}
	return page, nil
}

func (s *Server) mdmDevices(c fiber.Ctx) error {
	db := s.DB.WithContext(c.Context())
	query, err := mdmFilters(db.Table("qdt_mdm_device d").Joins("JOIN clients_site x ON x.id=d.site_id").
		Joins("JOIN clients_client cl ON cl.id=x.client_id").Where("d.site_id IN (?)", mdmSiteIDs(db, c)), c, "d.id")
	if err != nil {
		return err
	}
	page, err := mdmPage(c)
	if err != nil {
		return err
	}
	var count int64
	if err := query.Count(&count).Error; err != nil {
		return err
	}
	rows := []mdmDeviceView{}
	if err := query.Select("d.*,x.client_id,x.name AS site_name,cl.name AS client_name").
		Order("d.id DESC").Limit(50).Offset((page - 1) * 50).Find(&rows).Error; err != nil {
		return err
	}
	return c.JSON(fiber.Map{"results": rows, "count": count})
}

func (s *Server) mdmEvents(c fiber.Ctx) error {
	db := s.DB.WithContext(c.Context())
	// Deleting a planned device nulls the FK; its immutable audit snapshots
	// retain the original ID. Keep archived history addressable without a backfill.
	query, err := mdmFilters(db.Table("qdt_mdm_event e").Joins("JOIN clients_site x ON x.id=e.site_id").
		Where("e.site_id IN (?)", mdmSiteIDs(db, c)), c, "COALESCE(e.device_id, NULLIF(e.after_value->>'id','0')::bigint, (e.before_value->>'id')::bigint)")
	if err != nil {
		return err
	}
	page, err := mdmPage(c)
	if err != nil {
		return err
	}
	rows := []struct {
		ID          int64           `json:"id"`
		SiteID      int64           `json:"site_id"`
		Actor       string          `json:"actor"`
		Action      string          `json:"action"`
		BeforeValue json.RawMessage `json:"before_value"`
		AfterValue  json.RawMessage `json:"after_value"`
		CreatedAt   time.Time       `json:"created_at"`
	}{}
	var count int64
	if err := query.Count(&count).Error; err != nil {
		return err
	}
	if err := query.Select("e.id,e.site_id,e.actor,e.action,e.before_value,e.after_value,e.created_at").
		Order("e.id DESC").Limit(50).Offset((page - 1) * 50).Find(&rows).Error; err != nil {
		return err
	}
	return c.JSON(fiber.Map{"results": rows, "count": count})
}

func mdmInput(input map[string]json.RawMessage, current MDMDevice) (MDMDevice, error) {
	create := current.ID == 0
	for field := range input {
		switch field {
		case "name", "platform", "serial_number", "model_name", "assigned_to", "site_id", "version":
		default:
			return current, validationError{field: {"Dieses Feld ist nicht bearbeitbar."}}
		}
	}
	var site int64
	if json.Unmarshal(input["site_id"], &site) != nil || site <= 0 {
		return current, validationError{"site_id": {"Ein Standort ist erforderlich."}}
	}
	if !create && site != current.SiteID {
		return current, validationError{"site_id": {"Der Standort einer Vormerkung kann nicht geändert werden."}}
	}
	if !create {
		var version int64
		if json.Unmarshal(input["version"], &version) != nil || version != current.Version {
			return current, fiber.NewError(409, "Der Eintrag wurde geändert. Bitte neu laden.")
		}
	}
	current.SiteID = site
	for field, target := range map[string]*string{"name": &current.Name, "platform": &current.Platform,
		"serial_number": &current.SerialNumber, "model_name": &current.ModelName, "assigned_to": &current.AssignedTo} {
		raw, present := input[field]
		if !present && (field == "name" || field == "platform") {
			return current, validationError{field: {"Dieses Feld ist erforderlich."}}
		}
		if !present {
			continue
		}
		// Unlike the legacy serializer, identifiers and labels must be JSON strings.
		if jsonType(raw) != "str" {
			return current, validationError{field: {"Ein Textwert ist erforderlich."}}
		}
		value, problems := charField(raw, 255, false, true)
		if len(problems) > 0 {
			return current, validationError{field: problems}
		}
		*target = strings.TrimSpace(*value)
	}
	if current.Name == "" {
		return current, validationError{"name": {"Eine Gerätebezeichnung ist erforderlich."}}
	}
	switch current.Platform {
	case "android", "ios", "ipados":
	default:
		return current, validationError{"platform": {"Android, iOS oder iPadOS auswählen."}}
	}
	current.State = "planned"
	return current, nil
}

func mdmRecordEvent(tx *gorm.DB, c fiber.Ctx, action string, before, after MDMDevice) error {
	device := after
	if action == "delete" {
		device = before
	}
	// Persist only our explicit device projection, never request bodies or credentials.
	b, err := json.Marshal(before)
	if err != nil {
		return err
	}
	a, err := json.Marshal(after)
	if err != nil {
		return err
	}
	return tx.Exec(`INSERT INTO qdt_mdm_event(site_id,device_id,actor,action,before_value,after_value)
		VALUES(?,?,?,?,?::jsonb,?::jsonb)`, device.SiteID, device.ID, principal(c).User.Username, action, string(b), string(a)).Error
}

func (s *Server) mdmSaveDevice(c fiber.Ctx) error {
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	var saved MDMDevice
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var before MDMDevice
		action := "add"
		if c.Method() == fiber.MethodPut {
			id, err := identifier(c)
			if err != nil {
				return err
			}
			if err := tx.Where("site_id IN (?)", mdmSiteIDs(tx, c)).
				Clauses(clause.Locking{Strength: "UPDATE"}).First(&before, id).Error; err != nil {
				return err
			}
			action = "modify"
		}
		if before.ID != 0 && before.State != "planned" {
			return fiber.NewError(409, "Nur vorgemerkte Geräte können hier geändert werden.")
		}
		after, err := mdmInput(input, before)
		if err != nil {
			return err
		}
		var site struct{ ID int64 }
		if err := tx.Table("clients_site").Where("id = ? AND id IN (?)", after.SiteID, mdmSiteIDs(tx, c)).
			Clauses(clause.Locking{Strength: "SHARE"}).Take(&site).Error; err != nil {
			return err
		}
		if after == before {
			saved = before
			return nil
		}
		after.Version = before.Version + 1
		after.UpdatedAt = time.Now().UTC()
		if before.ID == 0 {
			after.CreatedAt = after.UpdatedAt
			if err := tx.Create(&after).Error; err != nil {
				return err
			}
		} else if err := tx.Model(&MDMDevice{}).Where("id = ?", before.ID).Select("name", "platform", "serial_number", "model_name", "assigned_to", "version", "updated_at").Updates(&after).Error; err != nil {
			return err
		}
		if err := mdmRecordEvent(tx, c, action, before, after); err != nil {
			return err
		}
		saved = after
		return nil
	})
	if err != nil {
		return err
	}
	if c.Method() == fiber.MethodPost {
		c.Status(fiber.StatusCreated)
	}
	return c.JSON(saved)
}

func (s *Server) mdmDeleteDevice(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	version, err := strconv.ParseInt(c.Query("version"), 10, 64)
	if err != nil || version <= 0 {
		return validationError{"version": {"Die aktuelle Version ist erforderlich."}}
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var device MDMDevice
		if err := tx.Where("site_id IN (?)", mdmSiteIDs(tx, c)).
			Clauses(clause.Locking{Strength: "UPDATE"}).First(&device, id).Error; err != nil {
			return err
		}
		if device.State != "planned" || device.Version != version {
			return fiber.NewError(409, "Nur die aktuelle Vormerkung kann entfernt werden. Bitte neu laden.")
		}
		if err := mdmRecordEvent(tx, c, "delete", device, MDMDevice{}); err != nil {
			return err
		}
		return tx.Delete(&device).Error
	})
	if err != nil {
		return err
	}
	return c.SendStatus(fiber.StatusNoContent)
}
