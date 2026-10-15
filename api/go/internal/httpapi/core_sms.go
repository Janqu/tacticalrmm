package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/gofiber/fiber/v3"
)

// twilioAPIBase is replaced only by tests.
var twilioAPIBase = "https://api.twilio.com"

func (s *Server) registerSMSTest(app *fiber.App) {
	app.Post("/core/smstest/", s.authenticate, require("can_edit_core_settings"), s.smsTest)
}

// smsTest is core.views.TwilioSMSTest with CoreSettings.send_sms(test=True).
func (s *Server) smsTest(c fiber.Ctx) error {
	row, err := readCore(s.DB.WithContext(c.Context()), false)
	if err != nil {
		return err
	}
	sid, token, from := checkResultText(row["twilio_account_sid"]), checkResultText(row["twilio_auth_token"]), checkResultText(row["twilio_number"])
	if sid == "" || token == "" || from == "" {
		return c.Status(400).JSON("All fields are required, including at least 1 recipient")
	}
	recipients, _ := row["sms_alert_recipients"].([]any)
	if len(recipients) == 0 {
		return c.Status(400).JSON("No sms recipients found")
	}
	for _, recipient := range recipients {
		message, err := sendTwilioSMS(c.Context(), sid, token, from, checkResultText(recipient), "TacticalRMM Test SMS")
		if err != nil {
			return err // transport failure: Django lets requests' exception escape (500)
		}
		if message != "" {
			return c.Status(400).JSON(message)
		}
	}
	return c.JSON("SMS Test sent successfully!")
}

// sendTwilioSMS posts one message. A non-2xx answer returns the text of
// str(TwilioRestException) (non-TTY form); err is reserved for transport failures.
func sendTwilioSMS(ctx context.Context, sid, token, from, to, body string) (string, error) {
	form := url.Values{"To": {to}, "From": {from}, "Body": {body}}
	endpoint := twilioAPIBase + "/2010-04-01/Accounts/" + url.PathEscape(sid) + "/Messages.json"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	request.SetBasicAuth(sid, token)
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return "", fmt.Errorf("twilio request failed")
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("twilio response failed")
	}
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return "", nil
	}
	message := "Unable to create record"
	var payload map[string]any
	if json.Unmarshal(data, &payload) == nil {
		if text, ok := payload["message"]; ok {
			message += ": " + pyStr(text)
		}
	}
	return fmt.Sprintf("HTTP %d error: %s", response.StatusCode, message), nil
}
