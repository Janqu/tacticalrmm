package servicemail

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type Messenger interface {
	Send(context.Context, string, string) (string, error)
	Account() string
}

func (w *WhatsApp) Account() string { return w.PhoneID }

var TelegramToken = regexp.MustCompile(`^[0-9]{5,20}:[a-zA-Z0-9_-]{20,200}$`)
var TelegramSecret = regexp.MustCompile(`^[a-zA-Z0-9_-]{16,256}$`)
var TelegramChat = regexp.MustCompile(`^[1-9][0-9]{0,15}$`)
var TwilioAccount = regexp.MustCompile(`^AC[0-9a-fA-F]{32}$`)
var TwilioMessageID = regexp.MustCompile(`^(SM|MM)[0-9a-fA-F]{32}$`)
var WhatsAppNumber = regexp.MustCompile(`^whatsapp:\+[1-9][0-9]{5,14}$`)

func providerHTTP(base *http.Client) *http.Client {
	if base == nil {
		base = http.DefaultClient
	}
	client := *base
	client.Timeout = 20 * time.Second
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &client
}
func ValidWebhook(raw, path string) bool {
	u, err := url.Parse(raw)
	return err == nil && len(raw) <= 2048 && u.Scheme == "https" && u.Host != "" && u.User == nil && u.Path == path && u.RawQuery == "" && u.Fragment == ""
}

type Telegram struct {
	Token, Secret, WebhookURL string
	Client                    *http.Client
}

func (t *Telegram) Account() string { return strings.SplitN(t.Token, ":", 2)[0] }
func (t *Telegram) Validate() error {
	if !TelegramToken.MatchString(t.Token) || !TelegramSecret.MatchString(t.Secret) || !ValidWebhook(t.WebhookURL, "/service_desk/channels/telegram/webhook/") {
		return errors.New("invalid Telegram configuration")
	}
	return nil
}
func (t *Telegram) call(ctx context.Context, method string, payload any, result any) error {
	if t.Validate() != nil {
		return errors.New("Telegram is not configured")
	}
	body, _ := json.Marshal(payload)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.telegram.org/bot"+t.Token+"/"+method, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	res, err := providerHTTP(t.Client).Do(req)
	if err != nil {
		return errors.New("Telegram request result unavailable")
	}
	defer res.Body.Close()
	var envelope struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 64*1024)).Decode(&envelope) != nil || !envelope.OK || json.Unmarshal(envelope.Result, result) != nil {
		return errors.New("Telegram request not confirmed")
	}
	return nil
}
func (t *Telegram) Send(ctx context.Context, recipient, body string) (string, error) {
	if !TelegramChat.MatchString(recipient) || strings.TrimSpace(body) == "" || utf8.RuneCountInString(body) > 4096 || strings.ContainsRune(body, 0) {
		return "", errors.New("invalid Telegram reply")
	}
	var result struct {
		MessageID int64 `json:"message_id"`
	}
	err := t.call(ctx, "sendMessage", map[string]any{"chat_id": recipient, "text": body, "link_preview_options": map[string]bool{"is_disabled": true}}, &result)
	if err != nil {
		return "", err
	}
	if result.MessageID < 1 {
		return "", errors.New("invalid Telegram message confirmation")
	}
	return "telegram-out:" + t.Account() + ":" + recipient + ":" + strconv.FormatInt(result.MessageID, 10), nil
}
func (t *Telegram) Register(ctx context.Context) error {
	var ok bool
	err := t.call(ctx, "setWebhook", map[string]any{"url": t.WebhookURL, "secret_token": t.Secret, "allowed_updates": []string{"message"}, "drop_pending_updates": false}, &ok)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("Telegram webhook not confirmed")
	}
	return nil
}

type TwilioWhatsApp struct {
	SID, AuthToken, From, WebhookURL string
	Client                           *http.Client
}

func (t *TwilioWhatsApp) Account() string { return t.SID + "/" + t.From }
func (t *TwilioWhatsApp) Validate() error {
	if !TwilioAccount.MatchString(t.SID) || len(t.AuthToken) < 16 || len(t.AuthToken) > 256 || strings.ContainsAny(t.AuthToken, " \x00\r\n\t") || !WhatsAppNumber.MatchString(t.From) || !ValidWebhook(t.WebhookURL, "/service_desk/channels/twilio/webhook/") {
		return errors.New("invalid Twilio WhatsApp configuration")
	}
	return nil
}

// Sign all posted fields, including new provider fields, against the configured public URL.
func (t *TwilioWhatsApp) Verify(params url.Values, signature string) bool {
	keys := make([]string, 0, len(params))
	for key := range params {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var data strings.Builder
	data.WriteString(t.WebhookURL)
	for _, key := range keys {
		values := append([]string(nil), params[key]...)
		sort.Strings(values)
		last := ""
		for i, value := range values {
			if i == 0 || value != last {
				data.WriteString(key)
				data.WriteString(value)
			}
			last = value
		}
	}
	hash := hmac.New(sha1.New, []byte(t.AuthToken))
	hash.Write([]byte(data.String()))
	supplied, err := base64.StdEncoding.DecodeString(signature)
	return err == nil && hmac.Equal(hash.Sum(nil), supplied)
}
func (t *TwilioWhatsApp) Send(ctx context.Context, recipient, body string) (string, error) {
	if t.Validate() != nil || !WhatsAppNumber.MatchString(recipient) || strings.TrimSpace(body) == "" || utf8.RuneCountInString(body) > 1600 || strings.ContainsRune(body, 0) {
		return "", errors.New("invalid Twilio WhatsApp reply")
	}
	form := url.Values{"From": {t.From}, "To": {recipient}, "Body": {body}}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.twilio.com/2010-04-01/Accounts/"+t.SID+"/Messages.json", strings.NewReader(form.Encode()))
	req.SetBasicAuth(t.SID, t.AuthToken)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := providerHTTP(t.Client).Do(req)
	if err != nil {
		return "", errors.New("Twilio reply result unavailable")
	}
	defer res.Body.Close()
	var result struct {
		SID string `json:"sid"`
	}
	if res.StatusCode != 201 || json.NewDecoder(io.LimitReader(res.Body, 64*1024)).Decode(&result) != nil || !TwilioMessageID.MatchString(result.SID) {
		return "", errors.New("Twilio reply not confirmed")
	}
	return "twilio:" + result.SID, nil
}

// Read the provider timestamp so delayed webhook retries cannot reopen the WhatsApp reply window.
func (t *TwilioWhatsApp) ReceivedAt(ctx context.Context, id, from string) (time.Time, error) {
	if t.Validate() != nil || !TwilioMessageID.MatchString(id) {
		return time.Time{}, errors.New("invalid Twilio message")
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.twilio.com/2010-04-01/Accounts/"+t.SID+"/Messages/"+id+".json", nil)
	req.SetBasicAuth(t.SID, t.AuthToken)
	res, err := providerHTTP(t.Client).Do(req)
	if err != nil {
		return time.Time{}, errors.New("Twilio message timestamp unavailable")
	}
	defer res.Body.Close()
	var msg struct {
		SID         string `json:"sid"`
		AccountSID  string `json:"account_sid"`
		From        string `json:"from"`
		To          string `json:"to"`
		DateCreated string `json:"date_created"`
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 64*1024)).Decode(&msg) != nil || msg.SID != id || msg.AccountSID != t.SID || msg.From != from || msg.To != t.From {
		return time.Time{}, errors.New("Twilio message not confirmed")
	}
	created, err := time.Parse(time.RFC1123Z, msg.DateCreated)
	if err != nil || created.After(time.Now().Add(5*time.Minute)) {
		return time.Time{}, errors.New("invalid Twilio timestamp")
	}
	return created.UTC(), nil
}
