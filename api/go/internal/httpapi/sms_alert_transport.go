package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"gorm.io/gorm"
)

type smsSettings struct{ SID, Token, From string }
type smsMessage struct {
	Body       string
	Recipients []string
}

var twilioSIDPattern = regexp.MustCompile(`^AC[0-9a-fA-F]{32}$`)

func coreSMSSettings(core map[string]any) smsSettings {
	return smsSettings{SID: checkResultText(core["twilio_account_sid"]), Token: checkResultText(core["twilio_auth_token"]), From: checkResultText(core["twilio_number"])}
}
func (s smsSettings) configured() bool {
	return twilioSIDPattern.MatchString(s.SID) && s.Token != "" && s.From != ""
}

func alertSMSMessage(tx *gorm.DB, m alertMailContext, recovery bool) (smsMessage, error) {
	mail, err := alertMailMessage(tx, m, recovery)
	if err != nil {
		return smsMessage{}, err
	}
	body := mail.Body
	if m.prefix == "agent" || (m.prefix == "check" && (recovery || m.source["check_type"] == "ping" || m.source["check_type"] == "eventlog")) {
		body = mail.Subject
	}
	if m.prefix == "check" && m.source["check_type"] == "script" && !recovery {
		body, _, _ = strings.Cut(body, "\n")
	}
	recipients := checkResultArray(m.template["text_recipients"])
	if len(recipients) == 0 {
		recipients = checkResultArray(m.core["sms_alert_recipients"])
	}
	out := smsMessage{Body: body}
	seen := map[string]bool{}
	for _, recipient := range recipients {
		number := strings.TrimSpace(checkResultText(recipient))
		if number != "" && !seen[number] {
			seen[number] = true
			out.Recipients = append(out.Recipients, number)
		}
	}
	if len(out.Recipients) == 0 {
		return out, errors.New("no SMS recipients configured")
	}
	// Twilio accepts at most 1600 characters; keep oversized script output bounded.
	runes := []rune(out.Body)
	if len(runes) > 1600 {
		out.Body = string(runes[:1599]) + "…"
	}
	return out, nil
}

func sendSMS(ctx context.Context, settings smsSettings, message smsMessage) error {
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return deliverAlertTwilioSMS(ctx, client, settings, message)
}

// Twilio Messages REST API: https://www.twilio.com/docs/messaging/api/message-resource
// Credentials never follow redirects or enter diagnostic text. Distinct from
// core_sms.sendTwilioSMS, which mirrors Django's smstest error strings.
func deliverAlertTwilioSMS(ctx context.Context, client *http.Client, settings smsSettings, message smsMessage) error {
	if !settings.configured() || len(message.Recipients) == 0 || len([]rune(message.Body)) > 1600 {
		return errors.New("invalid SMS configuration or message")
	}
	for _, recipient := range message.Recipients {
		form := url.Values{"From": {settings.From}, "To": {recipient}, "Body": {message.Body}}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.twilio.com/2010-04-01/Accounts/"+settings.SID+"/Messages.json", strings.NewReader(form.Encode()))
		if err != nil {
			return errors.New("cannot prepare SMS request")
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetBasicAuth(settings.SID, settings.Token)
		response, err := client.Do(req)
		if err != nil {
			return errors.New("SMS request outcome unknown")
		}
		data, readErr := io.ReadAll(io.LimitReader(response.Body, 64<<10))
		response.Body.Close()
		if readErr != nil || response.StatusCode != http.StatusCreated {
			return errors.New("SMS provider did not confirm message creation")
		}
		var receipt struct {
			SID string `json:"sid"`
		}
		if json.Unmarshal(data, &receipt) != nil || (!strings.HasPrefix(receipt.SID, "SM") && !strings.HasPrefix(receipt.SID, "MM")) {
			return errors.New("SMS provider returned an invalid receipt")
		}
	}
	return nil
}
