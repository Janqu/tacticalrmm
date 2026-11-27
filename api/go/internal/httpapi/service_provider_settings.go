package httpapi

import (
	"encoding/json"
	"strings"

	"github.com/Janqu/qdt-rmm-go/internal/servicemail"
	"github.com/gofiber/fiber/v3"
)

type telegramDocument struct {
	Enabled    bool   `json:"enabled"`
	Token      string `json:"token,omitempty"`
	Secret     string `json:"secret,omitempty"`
	WebhookURL string `json:"webhook_url"`
}

func (d telegramDocument) client() *servicemail.Telegram {
	return &servicemail.Telegram{Token: d.Token, Secret: d.Secret, WebhookURL: d.WebhookURL}
}

type twilioDocument struct {
	Enabled    bool   `json:"enabled"`
	SID        string `json:"sid"`
	AuthToken  string `json:"auth_token,omitempty"`
	From       string `json:"from"`
	WebhookURL string `json:"webhook_url"`
}

func (d twilioDocument) client() *servicemail.TwilioWhatsApp {
	return &servicemail.TwilioWhatsApp{SID: d.SID, AuthToken: d.AuthToken, From: d.From, WebhookURL: d.WebhookURL}
}
func (d serviceDeskDocument) validateProviders() error {
	t, w := d.Telegram, d.Twilio
	if (t.Token != "" && !servicemail.TelegramToken.MatchString(t.Token)) || (t.Secret != "" && !servicemail.TelegramSecret.MatchString(t.Secret)) || (t.WebhookURL != "" && !servicemail.ValidWebhook(t.WebhookURL, "/service_desk/channels/telegram/webhook/")) || (t.Enabled && t.client().Validate() != nil) {
		return fiber.NewError(400, "Telegram-Token, Webhook-Secret und öffentliche HTTPS-Webhook-Adresse prüfen.")
	}
	if (w.SID != "" && !servicemail.TwilioAccount.MatchString(w.SID)) || len(w.AuthToken) > 256 || strings.ContainsAny(w.AuthToken, " \x00\r\n\t") || (w.From != "" && !servicemail.WhatsAppNumber.MatchString(w.From)) || (w.WebhookURL != "" && !servicemail.ValidWebhook(w.WebhookURL, "/service_desk/channels/twilio/webhook/")) || (w.Enabled && w.client().Validate() != nil) {
		return fiber.NewError(400, "Twilio Account-SID, Auth-Token, WhatsApp-Absender und HTTPS-Webhook-Adresse prüfen.")
	}
	return nil
}

type messengerSettingsInput struct {
	Provider        string `json:"provider"`
	Enabled         bool   `json:"enabled"`
	Token           string `json:"token"`
	Secret          string `json:"secret"`
	SID             string `json:"sid"`
	From            string `json:"from"`
	WebhookURL      string `json:"webhook_url"`
	ClearSecrets    bool   `json:"clear_secrets"`
	ExpectedVersion int64  `json:"expected_version"`
}

func (d *serviceDeskDocument) applyProvider(p messengerSettingsInput) error {
	switch p.Provider {
	case "telegram":
		oldAccount, oldSecret := d.Telegram.client().Account(), d.Telegram.Secret
		d.Telegram.Enabled, d.Telegram.WebhookURL = p.Enabled, strings.TrimSpace(p.WebhookURL)
		if p.ClearSecrets {
			d.Telegram.Token, d.Telegram.Secret = "", ""
		}
		if p.Token != "" {
			d.Telegram.Token = p.Token
		}
		if p.Secret != "" {
			d.Telegram.Secret = p.Secret
		}
		if oldAccount != "" && oldAccount != d.Telegram.client().Account() && oldSecret == d.Telegram.Secret {
			return fiber.NewError(400, "Beim Wechsel des Telegram-Bots ein neues Webhook-Secret verwenden.")
		}
	case "twilio":
		d.Twilio.Enabled, d.Twilio.SID, d.Twilio.From, d.Twilio.WebhookURL = p.Enabled, strings.TrimSpace(p.SID), strings.TrimSpace(p.From), strings.TrimSpace(p.WebhookURL)
		if p.ClearSecrets {
			d.Twilio.AuthToken = ""
		}
		if p.Token != "" {
			d.Twilio.AuthToken = p.Token
		}
	default:
		return fiber.ErrNotFound
	}
	return nil
}
func serviceProvider(c fiber.Ctx) (string, error) {
	p := c.Params("provider")
	if automatic, ok := c.Locals("automatic_reply_channel").(string); ok {
		p = automatic
	}
	if p == "" {
		p = "meta"
	}
	if p != "meta" && p != "telegram" && p != "twilio" {
		return "", fiber.ErrNotFound
	}
	return p, nil
}
func channelName(p string) string {
	switch p {
	case "telegram":
		return "Telegram"
	case "twilio":
		return "Twilio WhatsApp"
	default:
		return "WhatsApp"
	}
}
func (c ServiceDeskConfig) messenger(p string) servicemail.Messenger {
	switch p {
	case "telegram":
		if c.Telegram != nil {
			return c.Telegram
		}
	case "twilio":
		if c.TwilioWhatsApp != nil {
			return c.TwilioWhatsApp
		}
	case "meta":
		if c.WhatsApp != nil {
			return c.WhatsApp
		}
	}
	return nil
}
func channelMax(p string) int {
	if p == "twilio" {
		return 1600
	}
	return 4096
}
func (s *Server) serviceProviderSettings(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	provider, err := serviceProvider(c)
	if err != nil || provider == "meta" {
		return fiber.ErrNotFound
	}
	store := s.ServiceDesk.Settings
	if store == nil {
		return fiber.ErrServiceUnavailable
	}
	if c.Method() == fiber.MethodPut {
		var input messengerSettingsInput
		if len(c.Body()) > 8192 || json.Unmarshal(c.Body(), &input) != nil {
			return fiber.ErrBadRequest
		}
		input.Provider = provider
		doc, _, err := store.current()
		if err != nil {
			return fiber.ErrServiceUnavailable
		}
		if err := store.save(serviceDeskSettingsInput{PortalURL: doc.PortalURL, MailEnabled: doc.MailEnabled, Mailbox: doc.Mailbox, Inboxes: doc.Inboxes, TenantID: doc.TenantID, ClientID: doc.ClientID, ExpectedVersion: input.ExpectedVersion, Provider: &input}); err != nil {
			return err
		}
	}
	doc, _, err := store.current()
	if err != nil {
		return fiber.ErrServiceUnavailable
	}
	if provider == "telegram" {
		t := doc.Telegram
		return c.JSON(fiber.Map{"provider": provider, "version": doc.Version, "enabled": t.Enabled, "webhook_url": t.WebhookURL, "token_configured": t.Token != "", "secret_configured": t.Secret != ""})
	}
	w := doc.Twilio
	return c.JSON(fiber.Map{"provider": provider, "version": doc.Version, "enabled": w.Enabled, "sid": w.SID, "from": w.From, "webhook_url": w.WebhookURL, "token_configured": w.AuthToken != ""})
}
