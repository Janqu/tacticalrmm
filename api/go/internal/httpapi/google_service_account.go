package httpapi

import (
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
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

type googleServiceAccount struct {
	client                *http.Client
	project, email, keyID string
	key                   *rsa.PrivateKey
	tokenURL, scope       string
	mu                    sync.Mutex
	accessToken           string
	expires               time.Time
}

// loadGoogleServiceAccount loads credentials without making a network
// request. Empty/missing files return nil; callers decide whether that is optional.
func loadGoogleServiceAccount(path, scope string) (*googleServiceAccount, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("cannot read Google credentials")
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 1<<20))
	if err != nil {
		return nil, errors.New("cannot read Google credentials")
	}
	return parseGoogleServiceAccount(data, scope)
}

func parseGoogleServiceAccount(data []byte, scope string) (*googleServiceAccount, error) {
	var credentials struct {
		Type         string `json:"type"`
		ProjectID    string `json:"project_id"`
		PrivateKeyID string `json:"private_key_id"`
		PrivateKey   string `json:"private_key"`
		ClientEmail  string `json:"client_email"`
		TokenURI     string `json:"token_uri"`
	}
	if json.Unmarshal(data, &credentials) != nil || credentials.Type != "service_account" || !regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$`).MatchString(credentials.ProjectID) || credentials.ClientEmail == "" {
		return nil, errors.New("invalid Google service-account credentials")
	}
	const tokenURL = "https://oauth2.googleapis.com/token"
	if credentials.TokenURI != "" && credentials.TokenURI != tokenURL {
		return nil, errors.New("unsupported Google OAuth endpoint")
	}
	block, _ := pem.Decode([]byte(credentials.PrivateKey))
	if block == nil {
		return nil, errors.New("invalid Google private key")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("invalid Google private key")
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok || key.N.BitLen() < 2048 || key.Validate() != nil {
		return nil, errors.New("invalid Google RSA private key")
	}
	return &googleServiceAccount{client: &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, project: credentials.ProjectID, email: credentials.ClientEmail, keyID: credentials.PrivateKeyID, key: key, tokenURL: tokenURL, scope: scope}, nil
}

func (p *googleServiceAccount) oauthToken(ctx context.Context) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	if p.accessToken != "" && now.Add(time.Minute).Before(p.expires) {
		return p.accessToken, nil
	}
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": p.keyID})
	claims, _ := json.Marshal(map[string]any{"iss": p.email, "scope": p.scope, "aud": p.tokenURL, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix()})
	signing := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signing))
	signature, err := rsa.SignPKCS1v15(rand.Reader, p.key, crypto.SHA256, digest[:])
	if err != nil {
		return "", errors.New("cannot sign Google credential assertion")
	}
	values := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {signing + "." + base64.RawURLEncoding.EncodeToString(signature)}}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, p.tokenURL, strings.NewReader(values.Encode()))
	if err != nil {
		return "", errors.New("invalid Google OAuth endpoint")
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := p.client.Do(request)
	if err != nil {
		return "", errors.New("Google credential exchange failed")
	}
	defer response.Body.Close()
	var token struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		TokenType   string `json:"token_type"`
	}
	if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&token) != nil || token.AccessToken == "" || token.ExpiresIn <= 0 || !strings.EqualFold(token.TokenType, "Bearer") {
		return "", errors.New("Google credential exchange rejected")
	}
	p.accessToken = token.AccessToken
	p.expires = now.Add(time.Duration(min(token.ExpiresIn, 3600)) * time.Second)
	return p.accessToken, nil
}

func (*googleServiceAccount) String() string   { return "Google service account" }
func (*googleServiceAccount) GoString() string { return "Google service account" }
