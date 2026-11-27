package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

// PushDeliveryError deliberately excludes device tokens and provider response text.
type PushDeliveryError struct {
	Unregistered bool
	RetryAfter   time.Duration
}

func (e *PushDeliveryError) Error() string { return "FCM delivery rejected" }

type PushSender struct {
	*googleServiceAccount
	sendURL string
}

// NewPushSender keeps the existing optional Firebase configuration behavior.
func NewPushSender(path string) (*PushSender, error) {
	account, err := loadGoogleServiceAccount(path, "https://www.googleapis.com/auth/firebase.messaging")
	if err != nil || account == nil {
		return nil, err
	}
	return &PushSender{googleServiceAccount: account, sendURL: "https://fcm.googleapis.com/v1/projects/" + account.project + "/messages:send"}, nil
}

func (p *PushSender) Send(ctx context.Context, deviceToken, title, body string) error {
	return p.SendData(ctx, deviceToken, title, body, nil)
}

// SendData adds FCM data keys the app uses for deep links.
func (p *PushSender) SendData(ctx context.Context, deviceToken, title, body string, data map[string]string) error {
	access, err := p.oauthToken(ctx)
	if err != nil {
		return err
	}
	message := map[string]any{"token": deviceToken, "notification": map[string]string{"title": title, "body": body}}
	if len(data) > 0 {
		message["data"] = data
	}
	payload, _ := json.Marshal(map[string]any{"message": message})
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, p.sendURL, bytes.NewReader(payload))
	if err != nil {
		return errors.New("invalid FCM endpoint")
	}
	request.Header.Set("Authorization", "Bearer "+access)
	request.Header.Set("Content-Type", "application/json")
	response, err := p.client.Do(request)
	if err != nil {
		return errors.New("FCM request failed; delivery outcome unknown")
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusOK {
		var result struct {
			Name string `json:"name"`
		}
		if json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&result) != nil || result.Name == "" {
			return errors.New("FCM response invalid; delivery outcome unknown")
		}
		return nil
	}
	var failure struct {
		Error struct {
			Details []struct {
				Type string `json:"@type"`
				Code string `json:"errorCode"`
			} `json:"details"`
		} `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&failure)
	rejection := &PushDeliveryError{}
	if response.StatusCode == http.StatusNotFound {
		for _, detail := range failure.Error.Details {
			if detail.Type == "type.googleapis.com/google.firebase.fcm.v1.FcmError" && detail.Code == "UNREGISTERED" {
				rejection.Unregistered = true
			}
		}
	}
	if response.StatusCode == http.StatusUnauthorized {
		p.mu.Lock()
		if p.accessToken == access {
			p.accessToken = ""
		}
		p.mu.Unlock()
		rejection.RetryAfter = time.Minute
	}
	if response.StatusCode == http.StatusTooManyRequests || response.StatusCode == http.StatusServiceUnavailable {
		rejection.RetryAfter = time.Minute
		raw := response.Header.Get("Retry-After")
		if seconds, err := strconv.ParseInt(raw, 10, 32); err == nil && seconds > 60 {
			rejection.RetryAfter = time.Duration(seconds) * time.Second
		} else if date, err := http.ParseTime(raw); err == nil && time.Until(date) > time.Minute {
			rejection.RetryAfter = time.Until(date)
		}
	}
	return rejection
}

// Keep service-account material and cached bearer tokens out of formatted logs.
func (p *PushSender) String() string   { return "Firebase push sender" }
func (p *PushSender) GoString() string { return fmt.Sprintf("%q", p.String()) }
