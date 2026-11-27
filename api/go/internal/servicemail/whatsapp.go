package servicemail

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

var WhatsAppID = regexp.MustCompile(`^[0-9]{5,30}$`)
var WhatsAppVersion = regexp.MustCompile(`^v[0-9]{1,3}\.0$`)

type WhatsApp struct {
	PhoneID, Version, Token, AppSecret, VerifyToken string
	BusinessID                                      string
	Client                                          *http.Client
}

func (w *WhatsApp) Validate() error {
	if !WhatsAppID.MatchString(w.PhoneID) || !WhatsAppVersion.MatchString(w.Version) || len(w.Token) < 16 || len(w.AppSecret) < 16 || len(w.VerifyToken) < 16 || len(w.Token) > 4096 || len(w.AppSecret) > 256 || len(w.VerifyToken) > 256 || strings.ContainsAny(w.Token+w.AppSecret+w.VerifyToken, " \x00\r\n\t") {
		return errors.New("invalid WhatsApp Business configuration")
	}
	return nil
}

func (w *WhatsApp) Verify(body []byte, signature string) bool {
	if !strings.HasPrefix(signature, "sha256=") {
		return false
	}
	supplied, err := hex.DecodeString(strings.TrimPrefix(signature, "sha256="))
	if err != nil {
		return false
	}
	hash := hmac.New(sha256.New, []byte(w.AppSecret))
	_, _ = hash.Write(body)
	return hmac.Equal(supplied, hash.Sum(nil))
}

func (w *WhatsApp) Send(ctx context.Context, recipient, body string) (string, error) {
	if w.Validate() != nil || !WhatsAppID.MatchString(recipient) || strings.TrimSpace(body) == "" || utf8.RuneCountInString(body) > 4096 || strings.ContainsRune(body, 0) {
		return "", errors.New("invalid WhatsApp reply")
	}
	payload, _ := json.Marshal(map[string]any{"messaging_product": "whatsapp", "recipient_type": "individual", "to": recipient, "type": "text", "text": map[string]any{"body": body, "preview_url": false}})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://graph.facebook.com/"+w.Version+"/"+w.PhoneID+"/messages", bytes.NewReader(payload))
	req.Header.Set("Authorization", "Bearer "+w.Token)
	req.Header.Set("Content-Type", "application/json")
	client := http.DefaultClient
	if w.Client != nil {
		client = w.Client
	}
	copy := *client
	copy.Timeout = 20 * time.Second
	copy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := copy.Do(req)
	if err != nil {
		return "", errors.New("WhatsApp send result unavailable")
	}
	defer res.Body.Close()
	var result struct {
		Messages []struct {
			ID string `json:"id"`
		} `json:"messages"`
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 64*1024)).Decode(&result) != nil || len(result.Messages) != 1 || result.Messages[0].ID == "" || len(result.Messages[0].ID) > 512 {
		return "", errors.New("WhatsApp message not confirmed")
	}
	return result.Messages[0].ID, nil
}
