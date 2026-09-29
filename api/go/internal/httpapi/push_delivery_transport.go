package httpapi

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// PushDeliveryError deliberately excludes device tokens and provider response text.
type PushDeliveryError struct {
	Unregistered bool
	RetryAfter   time.Duration
}

func (e *PushDeliveryError) Error() string { return "FCM delivery rejected" }

type PushSender struct {
	client                *http.Client
	project, email, keyID string
	key                   *rsa.PrivateKey
	tokenURL, sendURL     string
	mu                    sync.Mutex
	accessToken           string
	expires               time.Time
}

// NewPushSender loads a Firebase service-account JSON without making a network
// request. Empty/missing configuration disables push; malformed files fail closed.
func NewPushSender(path string) (*PushSender, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("cannot read Firebase credentials")
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 1<<20))
	if err != nil {
		return nil, errors.New("cannot read Firebase credentials")
	}
	var credentials struct {
		Type         string `json:"type"`
		ProjectID    string `json:"project_id"`
		PrivateKeyID string `json:"private_key_id"`
		PrivateKey   string `json:"private_key"`
		ClientEmail  string `json:"client_email"`
		TokenURI     string `json:"token_uri"`
	}
	if json.Unmarshal(data, &credentials) != nil || credentials.Type != "service_account" || !regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$`).MatchString(credentials.ProjectID) || credentials.ClientEmail == "" {
		return nil, errors.New("invalid Firebase service-account credentials")
	}
	const tokenURL = "https://oauth2.googleapis.com/token"
	if credentials.TokenURI != "" && credentials.TokenURI != tokenURL {
		return nil, errors.New("unsupported Firebase OAuth endpoint")
	}
	block, _ := pem.Decode([]byte(credentials.PrivateKey))
	if block == nil {
		return nil, errors.New("invalid Firebase private key")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("invalid Firebase private key")
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok || key.N.BitLen() < 2048 || key.Validate() != nil {
		return nil, errors.New("invalid Firebase RSA private key")
	}
	return &PushSender{client: &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, project: credentials.ProjectID, email: credentials.ClientEmail, keyID: credentials.PrivateKeyID, key: key, tokenURL: tokenURL, sendURL: "https://fcm.googleapis.com/v1/projects/" + credentials.ProjectID + "/messages:send"}, nil
}

func (p *PushSender) oauthToken(ctx context.Context) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	if p.accessToken != "" && now.Add(time.Minute).Before(p.expires) {
		return p.accessToken, nil
	}
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": p.keyID})
	claims, _ := json.Marshal(map[string]any{"iss": p.email, "scope": "https://www.googleapis.com/auth/firebase.messaging", "aud": p.tokenURL, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()})
	signing := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signing))
	signature, err := rsa.SignPKCS1v15(rand.Reader, p.key, crypto.SHA256, digest[:])
	if err != nil {
		return "", errors.New("cannot sign Firebase credential assertion")
	}
	values := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {signing + "." + base64.RawURLEncoding.EncodeToString(signature)}}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, p.tokenURL, strings.NewReader(values.Encode()))
	if err != nil {
		return "", errors.New("invalid Firebase OAuth endpoint")
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := p.client.Do(request)
	if err != nil {
		return "", errors.New("Firebase credential exchange failed")
	}
	defer response.Body.Close()
	var token struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		TokenType   string `json:"token_type"`
	}
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&token) != nil || token.AccessToken == "" || token.ExpiresIn <= 0 || !strings.EqualFold(token.TokenType, "Bearer") {
		return "", errors.New("Firebase credential exchange rejected")
	}
	p.accessToken = token.AccessToken
	p.expires = now.Add(time.Duration(min(token.ExpiresIn, 3600)) * time.Second)
	return p.accessToken, nil
}

func (p *PushSender) Send(ctx context.Context, deviceToken, title, body string) error {
	access, err := p.oauthToken(ctx)
	if err != nil {
		return err
	}
	payload, _ := json.Marshal(map[string]any{"message": map[string]any{"token": deviceToken, "notification": map[string]string{"title": title, "body": body}}})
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
