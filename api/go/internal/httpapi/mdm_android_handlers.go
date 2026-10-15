package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type androidConnection struct {
	ClientID       int64     `json:"client_id" gorm:"primaryKey"`
	EnterpriseName string    `json:"enterprise_name"`
	PolicyName     string    `json:"policy_name"`
	VerifiedAt     time.Time `json:"verified_at"`
	CreatedBy      string    `json:"created_by"`
}

func (androidConnection) TableName() string { return "qdt_mdm_android_connection" }

func mdmAdministrator(c fiber.Ctx) bool {
	p := principal(c)
	return p.User.IsSuperuser || (p.Role != nil && p.Role.IsSuperuser)
}

func androidUnavailable() error {
	return fiber.NewError(503, "Android Management ist serverseitig noch nicht eingerichtet.")
}
func androidFailure() error {
	return fiber.NewError(502, "Google-Anfrage fehlgeschlagen. Zugang, API-Freigabe und Kontingent prüfen. Es wurde kein automatischer Wiederholungsauftrag gesendet.")
}

func (s *Server) mdmConnectAndroid(c fiber.Ctx) error {
	if !mdmAdministrator(c) {
		return errForbidden()
	}
	if s.androidClient() == nil {
		return androidUnavailable()
	}
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	var connection androidConnection
	if len(input) != 3 || json.Unmarshal(input["client_id"], &connection.ClientID) != nil || connection.ClientID <= 0 ||
		json.Unmarshal(input["enterprise_name"], &connection.EnterpriseName) != nil || !androidEnterprisePattern.MatchString(connection.EnterpriseName) ||
		json.Unmarshal(input["policy_name"], &connection.PolicyName) != nil || !androidResource(connection.PolicyName, connection.EnterpriseName, "policies") {
		return validationError{"connection": {"Kunde, Enterprise-Name und Richtlinie derselben Enterprise sind erforderlich."}}
	}
	db := s.DB.WithContext(c.Context())
	var client struct{ ID int64 }
	if err := db.Table("clients_client").Where("id = ?", connection.ClientID).Take(&client).Error; err != nil {
		return err
	}
	for _, name := range []string{connection.EnterpriseName, connection.PolicyName} {
		var result struct {
			Name string `json:"name"`
		}
		if err := s.androidClient().request(c.Context(), "GET", name, nil, &result); err != nil || result.Name != name {
			return androidFailure()
		}
	}
	connection.CreatedBy, connection.VerifiedAt = principal(c).User.Username, time.Now().UTC()
	result := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&connection)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return fiber.NewError(409, "Kunde oder Enterprise ist bereits verbunden. Eine bestehende Verbindung wird nicht überschrieben.")
	}
	return c.Status(201).JSON(connection)
}

func mdmAndroidDevice(db *gorm.DB, c fiber.Ctx, id int64, lock bool) (MDMDevice, error) {
	var row MDMDevice
	query := db.Where("id = ? AND site_id IN (?)", id, mdmSiteIDs(db, c))
	if lock {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := query.Take(&row).Error; err != nil {
		return row, err
	}
	if row.Platform != "android" {
		return row, fiber.NewError(409, "Diese Aktion ist nur für Android verfügbar.")
	}
	return row, nil
}

func (s *Server) mdmEnrollAndroid(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	id, err := identifier(c)
	if err != nil {
		return err
	}
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	var version int64
	if len(input) != 1 || json.Unmarshal(input["version"], &version) != nil || version <= 0 {
		return validationError{"version": {"Die aktuelle Version ist erforderlich."}}
	}
	var row MDMDevice
	created := false
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		before, err := mdmAndroidDevice(tx, c, id, true)
		if err != nil {
			return err
		}
		if before.Version != version || before.State == "managed" || before.EnrollmentRevokeRequestedAt != nil {
			return fiber.NewError(409, "Gerätestatus geändert. Bitte neu laden.")
		}
		if s.androidClient() == nil {
			return androidUnavailable()
		}
		row = before
		if row.State == "enrolling" {
			return nil
		} // Recover the existing token; never blindly create another.
		var connection androidConnection
		if err := tx.Where("client_id = (SELECT client_id FROM clients_site WHERE id = ?)", row.SiteID).Take(&connection).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fiber.NewError(409, "Für diesen Kunden fehlt die Android-Enterprise-Verbindung.")
			}
			return err
		}
		row.State, row.EnrollmentNonce = "enrolling", uuid.NewString()
		row.AndroidEnterprise, row.AndroidPolicy = connection.EnterpriseName, connection.PolicyName
		row.UpdatedAt, row.Version = time.Now().UTC(), before.Version+1
		expires := row.UpdatedAt.Add(time.Hour + 5*time.Minute)
		row.EnrollmentExpiresAt = &expires
		if err := tx.Model(&MDMDevice{}).Where("id = ?", id).Select("state", "enrollment_nonce", "android_enterprise", "android_policy", "updated_at", "version", "enrollment_expires_at").Updates(&row).Error; err != nil {
			return err
		}
		created = true
		return mdmRecordEvent(tx, c, "enroll", before, row)
	})
	if err != nil {
		return err
	}
	var token androidToken
	if created {
		err = s.androidClient().request(c.Context(), "POST", row.AndroidEnterprise+"/enrollmentTokens", map[string]any{
			"duration": "3600s", "oneTimeOnly": true, "allowPersonalUsage": "PERSONAL_USAGE_DISALLOWED",
			"policyName": row.AndroidPolicy, "additionalData": row.EnrollmentNonce,
		}, &token)
	} else if row.EnrollmentName != "" {
		err = s.androidClient().request(c.Context(), "GET", row.EnrollmentName, nil, &token)
	} else {
		// Google token GET/list omit additionalData, so an unknown creation
		// result cannot safely be recovered by scanning tokens.
		return fiber.NewError(409, "Registrierung noch ungeklärt. Gerätestatus abgleichen oder den Anbieterbestand administrativ prüfen; es wurde kein neuer Code erstellt.")
	}
	if err != nil {
		var api *androidAPIError
		// Only a definite rejection of the creation request makes a new attempt safe.
		if created && errors.As(err, &api) && (api.status == 400 || api.status == 401 || api.status == 403 || api.status == 404) {
			if resetErr := s.mdmRejectedEnrollment(c, row); resetErr != nil {
				return resetErr
			}
		}
		return androidFailure()
	}
	if token.Name == "" || !token.Expiration.After(time.Now()) {
		return fiber.NewError(409, "Kein gültiger Code verfügbar. Zuerst den Gerätestatus abgleichen; es wurde kein neuer Code erstellt.")
	}
	if !androidResource(token.Name, row.AndroidEnterprise, "enrollmentTokens") ||
		(created && (token.AdditionalData != row.EnrollmentNonce || token.PolicyName != row.AndroidPolicy || !token.OneTimeOnly)) ||
		(!created && token.Name != row.EnrollmentName) || token.AllowPersonalUsage != "PERSONAL_USAGE_DISALLOWED" ||
		token.QRCode == "" || !json.Valid([]byte(token.QRCode)) || token.Expiration.After(time.Now().Add(66*time.Minute)) {
		return androidFailure()
	}
	result := s.DB.WithContext(c.Context()).Model(&MDMDevice{}).
		Where("id = ? AND state = 'enrolling' AND enrollment_nonce = ? AND enrollment_revoke_requested_at IS NULL AND site_id IN (?)", id, row.EnrollmentNonce, mdmSiteIDs(s.DB.WithContext(c.Context()), c)).
		Updates(map[string]any{"enrollment_name": token.Name, "enrollment_expires_at": token.Expiration})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return fiber.NewError(409, "Gerät inzwischen registriert oder Zugriff geändert. Bitte neu laden.")
	}
	return c.JSON(fiber.Map{"qr_code": token.QRCode, "expires_at": token.Expiration, "device_id": id})
}

func (s *Server) mdmRejectedEnrollment(c fiber.Ctx, row MDMDevice) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Context()), 5*time.Second)
	defer cancel()
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var before MDMDevice
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&before, row.ID).Error; err != nil {
			return err
		}
		if before.State != "enrolling" || before.EnrollmentNonce != row.EnrollmentNonce {
			return nil
		}
		after := before
		after.State, after.EnrollmentNonce, after.AndroidEnterprise, after.AndroidPolicy = "planned", "", "", ""
		after.EnrollmentExpiresAt = nil
		after.Version++
		after.UpdatedAt = time.Now().UTC()
		if err := tx.Model(&MDMDevice{}).Where("id = ?", row.ID).Select("state", "enrollment_nonce", "android_enterprise", "android_policy", "enrollment_expires_at", "version", "updated_at").Updates(&after).Error; err != nil {
			return err
		}
		return mdmRecordEvent(tx, c, "enroll_failed", before, after)
	})
}

// Revoking the code prevents future use, not an enrollment already in flight.
// Keep the nonce/name and device reservation so late reports still reconcile.
func (s *Server) mdmRevokeAndroidEnrollment(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	var version int64
	if len(input) != 1 || json.Unmarshal(input["version"], &version) != nil || version <= 0 {
		return validationError{"version": {"Die aktuelle Version ist erforderlich."}}
	}
	var row MDMDevice
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		before, err := mdmAndroidDevice(tx, c, id, true)
		if err != nil {
			return err
		}
		if before.Version != version {
			return fiber.NewError(409, "Gerätestatus geändert. Bitte neu laden.")
		}
		if s.androidClient() == nil {
			return androidUnavailable()
		}
		if before.EnrollmentNonce == "" || !androidResource(before.EnrollmentName, before.AndroidEnterprise, "enrollmentTokens") {
			return fiber.NewError(409, "Der Registrierungscode ist nicht eindeutig bekannt. Anbieterbestand administrativ prüfen.")
		}
		row = before
		if row.EnrollmentRevokeRequestedAt != nil {
			return nil
		}
		if row.State != "enrolling" {
			return fiber.NewError(409, "Nur ausstehende Registrierungscodes können widerrufen werden.")
		}
		now := time.Now().UTC()
		row.EnrollmentRevokeRequestedAt, row.UpdatedAt, row.Version = &now, now, before.Version+1
		if err := tx.Model(&MDMDevice{}).Where("id = ?", id).Select("enrollment_revoke_requested_at", "updated_at", "version").Updates(&row).Error; err != nil {
			return err
		}
		return mdmRecordEvent(tx, c, "revoke_requested", before, row)
	})
	if err != nil {
		return err
	}
	if row.EnrollmentRevokedAt != nil {
		return c.JSON(fiber.Map{"revoked": true})
	}
	// DELETE is idempotent. A missing known token is already unusable; all other
	// errors retain the request marker and block QR display until explicit retry.
	err = s.androidClient().request(c.Context(), "DELETE", row.EnrollmentName, nil, nil)
	var api *androidAPIError
	if err != nil && !(errors.As(err, &api) && api.status == 404) {
		return androidFailure()
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Context()), 5*time.Second)
	defer cancel()
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var before MDMDevice
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&before, id).Error; err != nil {
			return err
		}
		if before.EnrollmentNonce != row.EnrollmentNonce || before.EnrollmentName != row.EnrollmentName || before.EnrollmentRevokeRequestedAt == nil {
			return fiber.NewError(409, "Registrierung inzwischen geändert. Bitte neu laden.")
		}
		if before.EnrollmentRevokedAt != nil {
			return nil
		}
		after := before
		now := time.Now().UTC()
		after.EnrollmentRevokedAt, after.UpdatedAt, after.Version = &now, now, before.Version+1
		if err := tx.Model(&MDMDevice{}).Where("id = ?", id).Select("enrollment_revoked_at", "updated_at", "version").Updates(&after).Error; err != nil {
			return err
		}
		return mdmRecordEvent(tx, c, "token_revoked", before, after)
	})
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"revoked": true})
}

func (s *Server) mdmSyncAndroid(c fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.Context(), 30*time.Second)
	defer cancel()
	id, err := identifier(c)
	if err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	row, err := mdmAndroidDevice(db, c, id, false)
	if err != nil {
		return err
	}
	if s.androidClient() == nil {
		return androidUnavailable()
	}
	if row.EnrollmentNonce == "" || row.AndroidEnterprise == "" {
		return fiber.NewError(409, "Für dieses Gerät wurde noch keine Registrierung begonnen.")
	}
	var remote androidDevice
	if row.AndroidDeviceName != "" {
		err = s.androidClient().request(ctx, "GET", row.AndroidDeviceName, nil, &remote)
	} else {
		remote, err = s.androidClient().findDevice(ctx, row.AndroidEnterprise, row.EnrollmentNonce)
	}
	if err != nil {
		return androidFailure()
	}
	if remote.Name == "" {
		return c.JSON(fiber.Map{"registered": false})
	}
	if !androidResource(remote.Name, row.AndroidEnterprise, "devices") || remote.EnrollmentTokenData != row.EnrollmentNonce ||
		remote.Ownership != "COMPANY_OWNED" || remote.ManagementMode != "DEVICE_OWNER" ||
		(row.AndroidDeviceName != "" && remote.Name != row.AndroidDeviceName) ||
		(row.EnrollmentName != "" && remote.EnrollmentTokenName != row.EnrollmentName) {
		return fiber.NewError(409, "Die Google-Rückmeldung passt nicht zu dieser Firmenregistrierung.")
	}
	if row.SerialNumber != "" && row.SerialNumber != remote.HardwareInfo.SerialNumber {
		return fiber.NewError(409, "Die gemeldete Seriennummer stimmt nicht mit der Vormerkung überein.")
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		before, err := mdmAndroidDevice(tx, c, id, true)
		if err != nil {
			return err
		}
		if before.Version != row.Version || before.EnrollmentNonce != row.EnrollmentNonce {
			return fiber.NewError(409, "Gerätestatus inzwischen geändert. Bitte neu laden.")
		}
		after := before
		now := time.Now().UTC()
		after.State, after.AndroidDeviceName = "managed", remote.Name
		after.ProviderState, after.AppliedState, after.AppliedPolicy = remote.State, remote.AppliedState, remote.AppliedPolicyName
		after.ReportedSerial, after.ReportedModel, after.OSVersion = remote.HardwareInfo.SerialNumber, remote.HardwareInfo.Model, remote.SoftwareInfo.AndroidVersion
		after.PolicyCompliant, after.LastSeen, after.SyncedAt = remote.PolicyCompliant, remote.LastStatusReportTime, &now
		after.UpdatedAt, after.Version = now, before.Version+1
		if err := tx.Model(&MDMDevice{}).Where("id = ?", id).Select("state", "android_device_name", "provider_state", "applied_state", "applied_policy", "reported_serial", "reported_model", "os_version", "policy_compliant", "last_seen", "synced_at", "updated_at", "version").Updates(&after).Error; err != nil {
			return err
		}
		return mdmRecordEvent(tx, c, "sync", before, after)
	})
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"registered": true})
}
