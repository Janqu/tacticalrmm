package httpapi

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/gofiber/fiber/v3"
)

type backupProtection struct {
	State     string    `json:"state"`
	Message   string    `json:"message"`
	Mode      string    `json:"mode"`
	Days      int       `json:"days"`
	Years     int       `json:"years"`
	CheckedAt time.Time `json:"checked_at"`
}

func (s *Server) backupStorageProtection(c fiber.Ctx) error {
	var cfg *BackupS3Config
	var err error
	if c.Params("pk") != "" {
		id, e := identifier(c)
		if e != nil {
			return e
		}
		var storage backupStorage
		if err := s.DB.WithContext(c.Context()).Table("qdt_backup_storage").Where("id=?", id).Take(&storage).Error; err != nil {
			return lookupError(err, "BackupStorage")
		}
		value := backupStorageConfig(storage)
		cfg = &value
	} else {
		cfg, err = s.backupS3Config(c.Context())
	}
	if err != nil {
		return err
	}
	c.Set("Cache-Control", "no-store")
	if cfg == nil || !cfg.Enabled() || !cfg.Valid() {
		return c.JSON(backupProtection{State: "unknown", Message: "Kein vollständig konfiguriertes S3-Ziel.", CheckedAt: time.Now().UTC()})
	}
	ctx, cancel := context.WithTimeout(c.Context(), 10*time.Second)
	defer cancel()
	result := cfg.protection(ctx)
	return c.JSON(result)
}

// Bucket defaults describe future writes, never prove that existing objects or
// recovery keys are protected. This probe only performs GET requests.
func (cfg BackupS3Config) protection(ctx context.Context) backupProtection {
	result := backupProtection{State: "unknown", CheckedAt: time.Now().UTC(), Message: "Object-Lock-Konfiguration konnte nicht geprüft werden."}
	resp, err := cfg.requestQuery(ctx, http.MethodGet, "", nil, url.Values{"object-lock": {""}})
	if err != nil {
		return result
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 65537))
	if err != nil || len(raw) > 65536 {
		return result
	}
	if resp.StatusCode != http.StatusOK {
		var failure struct{ Code string }
		if xml.Unmarshal(raw, &failure) == nil && resp.StatusCode == 404 && failure.Code == "ObjectLockConfigurationNotFoundError" {
			result.State = "unprotected"
			result.Message = "Object Lock ist für diesen Bucket nicht aktiviert."
		} else {
			result.Message = fmt.Sprintf("Object Lock nicht nachweisbar (HTTP %d). Leseberechtigung und Unterstützung des Anbieters prüfen.", resp.StatusCode)
		}
		return result
	}
	var config struct {
		XMLName xml.Name `xml:"ObjectLockConfiguration"`
		Enabled string   `xml:"ObjectLockEnabled"`
		Rule    struct {
			Retention struct {
				Mode  string
				Days  int
				Years int
			} `xml:"DefaultRetention"`
		}
	}
	if xml.Unmarshal(raw, &config) != nil {
		return result
	}
	retention := config.Rule.Retention
	if config.Enabled != "Enabled" || (retention.Days <= 0 && retention.Years <= 0) {
		result.State = "unprotected"
		result.Message = "Keine automatische Aufbewahrungssperre für neue Objekte konfiguriert."
		return result
	}
	if (retention.Mode != "COMPLIANCE" && retention.Mode != "GOVERNANCE") || retention.Days < 0 || retention.Years < 0 || (retention.Days > 0 && retention.Years > 0) {
		return result
	}
	result.State = "configured"
	result.Mode = retention.Mode
	result.Days = retention.Days
	result.Years = retention.Years
	result.Message = "Bucket-Standard erkannt. Bestehende Objektversionen, Wiederherstellung nach Löschmarkern und getrennte Zugänge sind damit nicht geprüft."
	if retention.Mode == "GOVERNANCE" {
		result.Message += " Berechtigte Administratoren können Governance-Sperren umgehen."
	}
	return result
}
