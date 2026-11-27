package httpapi

import (
	"encoding/json"
	"strings"

	"github.com/Janqu/qdt-rmm-go/internal/servicemail"
	"github.com/gofiber/fiber/v3"
)

type whatsappDocument struct {
	Enabled     bool   `json:"enabled"`
	BusinessID  string `json:"business_id"`
	PhoneID     string `json:"phone_id"`
	APIVersion  string `json:"api_version"`
	Token       string `json:"token,omitempty"`
	AppSecret   string `json:"app_secret,omitempty"`
	VerifyToken string `json:"verify_token,omitempty"`
}

func (d whatsappDocument) client() *servicemail.WhatsApp {
	return &servicemail.WhatsApp{BusinessID: d.BusinessID, PhoneID: d.PhoneID, Version: d.APIVersion, Token: d.Token, AppSecret: d.AppSecret, VerifyToken: d.VerifyToken}
}
func (d whatsappDocument) validate() error {
	if (d.BusinessID != "" && !servicemail.WhatsAppID.MatchString(d.BusinessID)) || len(d.Token) > 4096 || len(d.AppSecret) > 256 || len(d.VerifyToken) > 256 || strings.ContainsAny(d.Token+d.AppSecret+d.VerifyToken, " \x00\r\n\t") || (d.PhoneID != "" && !servicemail.WhatsAppID.MatchString(d.PhoneID)) || (d.APIVersion != "" && !servicemail.WhatsAppVersion.MatchString(d.APIVersion)) {
		return fiber.NewError(400, "WhatsApp-Zugang und IDs prüfen.")
	}
	if d.Enabled && d.client().Validate() != nil {
		return fiber.NewError(400, "Für WhatsApp sind Telefonnummer-ID, API-Version, Zugriffstoken, App-Secret und Verify-Token erforderlich.")
	}
	return nil
}

type whatsappSettingsInput struct {
	Enabled         bool   `json:"enabled"`
	BusinessID      string `json:"business_id"`
	PhoneID         string `json:"phone_id"`
	APIVersion      string `json:"api_version"`
	Token           string `json:"token"`
	AppSecret       string `json:"app_secret"`
	VerifyToken     string `json:"verify_token"`
	ClearSecrets    bool   `json:"clear_secrets"`
	ExpectedVersion int64  `json:"expected_version"`
}

func (s *Server) serviceWhatsAppSettings(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	store := s.ServiceDesk.Settings
	if store == nil {
		return fiber.NewError(503, "Die Einstellungsverwaltung ist nicht freigeschaltet.")
	}
	if c.Method() == fiber.MethodPut {
		var input whatsappSettingsInput
		if len(c.Body()) > 8192 || json.Unmarshal(c.Body(), &input) != nil {
			return fiber.NewError(400, "Ungültige WhatsApp-Einstellungen.")
		}
		doc, _, err := store.current()
		if err != nil {
			return fiber.NewError(503, "Einstellungen konnten nicht geladen werden.")
		}
		if err := store.save(serviceDeskSettingsInput{PortalURL: doc.PortalURL, MailEnabled: doc.MailEnabled, Mailbox: doc.Mailbox, Inboxes: doc.Inboxes, TenantID: doc.TenantID, ClientID: doc.ClientID, ExpectedVersion: input.ExpectedVersion, WhatsApp: &input}); err != nil {
			return err
		}
	}
	doc, _, err := store.current()
	if err != nil {
		return fiber.NewError(503, "Einstellungen konnten nicht geladen werden.")
	}
	w := doc.WhatsApp
	return c.JSON(fiber.Map{"version": doc.Version, "enabled": w.Enabled, "phone_id": w.PhoneID, "business_id": w.BusinessID, "api_version": w.APIVersion, "token_configured": w.Token != "", "app_secret_configured": w.AppSecret != "", "verify_token_configured": w.VerifyToken != ""})
}
