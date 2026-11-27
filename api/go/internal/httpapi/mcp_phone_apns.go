package httpapi

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
)

// apnsSender delivers approval notifications straight to Apple, without Firebase.
// Configured by QDT_APNS_KEY_FILE (.p8), QDT_APNS_KEY_ID, QDT_APNS_TEAM_ID and
// QDT_APNS_TOPIC (bundle id). QDT_APNS_PRODUCTION=true targets the production
// gateway; otherwise the sandbox used by development-signed builds.
type apnsSender struct {
	keyID, teamID, topic, url string
	key                       *ecdsa.PrivateKey
	client                    *http.Client

	mu     sync.Mutex
	jwt    string
	issued time.Time
}

var apnsHexToken = regexp.MustCompile(`^[0-9a-f]{64,200}$`)
var apnsIdentifier = regexp.MustCompile(`^[A-Z0-9]{10}$`)

const mcpPhoneAPNSTTL = 90 * 24 * time.Hour

func newAPNSSender() (*apnsSender, error) {
	path, keyID, teamID, topic := os.Getenv("QDT_APNS_KEY_FILE"), os.Getenv("QDT_APNS_KEY_ID"), os.Getenv("QDT_APNS_TEAM_ID"), os.Getenv("QDT_APNS_TOPIC")
	if path == "" {
		return nil, nil
	}
	if !apnsIdentifier.MatchString(keyID) || !apnsIdentifier.MatchString(teamID) || topic == "" {
		return nil, errors.New("invalid APNs configuration")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("cannot read APNs key")
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, errors.New("invalid APNs key")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	key, ok := parsed.(*ecdsa.PrivateKey)
	if err != nil || !ok || key.Curve != elliptic.P256() {
		return nil, errors.New("invalid APNs key")
	}
	host := "https://api.sandbox.push.apple.com"
	if os.Getenv("QDT_APNS_PRODUCTION") == "true" {
		host = "https://api.push.apple.com"
	}
	return &apnsSender{keyID: keyID, teamID: teamID, topic: topic, url: host + "/3/device/", key: key,
		client: &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// token reuses the provider JWT; Apple rejects refreshes more often than every
// 20 minutes and tokens older than an hour.
func (a *apnsSender) token() (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.jwt != "" && time.Since(a.issued) < 40*time.Minute {
		return a.jwt, nil
	}
	now := time.Now()
	enc := base64.RawURLEncoding.EncodeToString
	header, _ := json.Marshal(map[string]string{"alg": "ES256", "kid": a.keyID})
	claims, _ := json.Marshal(map[string]any{"iss": a.teamID, "iat": now.Unix()})
	signing := enc(header) + "." + enc(claims)
	digest := sha256.Sum256([]byte(signing))
	r, s, err := ecdsa.Sign(rand.Reader, a.key, digest[:])
	if err != nil {
		return "", errors.New("cannot sign APNs token")
	}
	pad := func(n *big.Int) []byte { out := make([]byte, 32); n.FillBytes(out); return out }
	a.jwt, a.issued = signing+"."+enc(append(pad(r), pad(s)...)), now
	return a.jwt, nil
}

// apnsError deliberately omits the device token.
type apnsError struct {
	Status int
	Reason string
}

func (e *apnsError) Error() string { return fmt.Sprintf("APNs rejected (%d %s)", e.Status, e.Reason) }

func (a *apnsSender) send(ctx context.Context, deviceToken, title, body string, data map[string]string) error {
	if !apnsHexToken.MatchString(deviceToken) {
		return errors.New("invalid APNs device token")
	}
	jwt, err := a.token()
	if err != nil {
		return err
	}
	message := map[string]any{"aps": map[string]any{"alert": map[string]string{"title": title, "body": body}, "sound": "default"}}
	for k, v := range data {
		message[k] = v
	}
	// ponytail: firebase_messaging only routes notifications carrying gcm.message_id;
	// a random one lets the app handle these taps without a native notification handler.
	message["gcm.message_id"] = mcpOAuthRandom()
	payload, _ := json.Marshal(message)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, a.url+deviceToken, bytes.NewReader(payload))
	if err != nil {
		return errors.New("invalid APNs endpoint")
	}
	request.Header.Set("authorization", "bearer "+jwt)
	request.Header.Set("apns-topic", a.topic)
	request.Header.Set("apns-push-type", "alert")
	request.Header.Set("apns-priority", "10")
	request.Header.Set("apns-expiration", fmt.Sprint(time.Now().Add(3*time.Minute).Unix()))
	response, err := a.client.Do(request)
	if err != nil {
		return errors.New("APNs request failed; delivery outcome unknown")
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusOK {
		return nil
	}
	var failure struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&failure)
	if failure.Reason == "ExpiredProviderToken" || failure.Reason == "InvalidProviderToken" {
		a.mu.Lock()
		a.jwt = ""
		a.mu.Unlock()
	}
	return &apnsError{Status: response.StatusCode, Reason: failure.Reason}
}

var mcpPhoneBindAPNSToken = redis.NewScript(`
if redis.call('GET', KEYS[1]) ~= ARGV[1] then return 0 end
if ARGV[4] == 'true' and redis.call('EXISTS', KEYS[3]) == 0 then return 0 end
redis.call('SET', KEYS[2], ARGV[1] .. ':' .. ARGV[2], 'EX', ARGV[3])
return 1`)

// registerAPNSToken binds the token to the current pairing in one Redis operation.
func (g *mcpPhoneGate) registerAPNSToken(c fiber.Ctx) error {
	var input struct {
		Token string `json:"token"`
	}
	if json.Unmarshal(c.Body(), &input) != nil || !apnsHexToken.MatchString(input.Token) {
		return fiber.ErrBadRequest
	}
	prefix := g.prefix()
	bound, err := mcpPhoneBindAPNSToken.Run(c.Context(), g.server.Login.Redis,
		[]string{prefix + "device", prefix + "apns-token", prefix + "public-key"},
		mcpOAuthHash(c.Cookies(mcpPhoneCookie)), input.Token, int(mcpPhoneAPNSTTL.Seconds()), strconv.FormatBool(g.requireSignatures)).Int()
	if err != nil {
		return fiber.ErrServiceUnavailable
	}
	if bound != 1 {
		return fiber.ErrForbidden
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func (g *mcpPhoneGate) pairedAPNSToken(ctx context.Context) string {
	if g.server.Login.Redis == nil {
		return ""
	}
	prefix := g.prefix()
	pair, err := g.server.Login.Redis.MGet(ctx, prefix+"device", prefix+"apns-token", prefix+"public-key").Result()
	if err != nil || len(pair) != 3 || (g.requireSignatures && pair[2] == nil) {
		return ""
	}
	device, _ := pair[0].(string)
	binding, _ := pair[1].(string)
	owner, token, ok := strings.Cut(binding, ":")
	if !ok || device == "" || device != owner || !apnsHexToken.MatchString(token) {
		return ""
	}
	return token
}

// notifyAPNS is best effort like the FCM path: requests expire after three minutes.
func (g *mcpPhoneGate) notifyAPNS(ctx context.Context, tool, client string) bool {
	if g.apns == nil {
		return false
	}
	token := g.pairedAPNSToken(ctx)
	if token == "" {
		return false
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		err := g.apns.send(ctx, token, "MCP-Freigabe", client+" möchte "+tool+" ausführen", map[string]string{"type": "mcp_flow_approval"})
		if err != nil && g.server.Logger != nil {
			g.server.Logger.Warn("MCP phone APNs push failed", "owner_id", g.owner, "error", err)
		}
	}()
	return true
}
