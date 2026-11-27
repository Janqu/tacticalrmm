package httpapi

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
)

type mcpPhoneDecision struct {
	Allow     *bool  `json:"allow"`
	Nonce     string `json:"nonce"`
	Signature string `json:"signature"`
	// Trust also lets the request's OAuth connection through for mcpPhoneTrustTTL.
	Trust bool `json:"trust"`
}

func mcpPhoneBytes(value string, size int) []byte {
	if len(value) != base64.RawURLEncoding.EncodedLen(size) {
		return nil
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(value)
	if err != nil || len(raw) != size {
		return nil
	}
	return raw
}

func mcpPhonePublicKey(encoded string) *ecdsa.PublicKey {
	key, _ := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), mcpPhoneBytes(encoded, 65))
	return key
}

func verifyMCPPhoneSignature(publicKey, kind, id, nonce string, allow bool, signature string) bool {
	key := mcpPhonePublicKey(publicKey)
	if key == nil || mcpPhoneBytes(nonce, 32) == nil || len(signature) > base64.RawURLEncoding.EncodedLen(72) {
		return false
	}
	der, err := base64.RawURLEncoding.Strict().DecodeString(signature)
	if err != nil {
		return false
	}
	digest := sha256.Sum256([]byte("qdt-mcp-phone-v1\n" + kind + "\n" + id + "\n" + nonce + "\n" + strconv.FormatBool(allow)))
	return ecdsa.VerifyASN1(key, digest[:], der)
}

func mcpScheduledChallenge(cookie, id string) string {
	mac := hmac.New(sha256.New, []byte(cookie))
	_, _ = mac.Write([]byte("qdt-mcp-flow-v1\x00" + id))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (g *mcpPhoneGate) signingKey(c fiber.Ctx) (string, error) {
	key, err := g.server.Login.Redis.Get(c.Context(), g.prefix()+"public-key").Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return "", fiber.ErrServiceUnavailable
	}
	return key, nil
}

func (g *mcpPhoneGate) allowDecision(key, kind, id string, input mcpPhoneDecision) bool {
	if key == "" {
		return !g.requireSignatures
	}
	return verifyMCPPhoneSignature(key, kind, id, input.Nonce, *input.Allow, input.Signature)
}

func (g *mcpPhoneGate) pairChallenge(c fiber.Ctx) error {
	var input struct {
		PublicKey string `json:"public_key"`
	}
	if json.Unmarshal(c.Body(), &input) != nil || mcpPhonePublicKey(input.PublicKey) == nil {
		return fiber.ErrBadRequest
	}
	key, err := g.signingKey(c)
	if err != nil {
		return err
	}
	if (key == "" && !g.requireSignatures) || (key != "" && key != input.PublicKey) {
		return fiber.ErrForbidden
	}
	nonce := mcpOAuthRandom()
	if err := g.server.Login.Redis.Set(c.Context(), g.prefix()+"pair:"+nonce, input.PublicKey, 2*time.Minute).Err(); err != nil {
		return fiber.ErrServiceUnavailable
	}
	return c.JSON(fiber.Map{"nonce": nonce})
}

// A recovered session may use the pinned key. First enrollment also needs the out-of-band code.
var mcpPhonePair = redis.NewScript(`
local key = redis.call('GET', KEYS[1])
if ARGV[1] == '' then
  if key then return 0 end
else
  if (key and key ~= ARGV[1]) or (not key and ARGV[2] ~= '1') then return 0 end
  if redis.call('GET', KEYS[3]) ~= ARGV[1] then return 0 end
  redis.call('DEL', KEYS[3])
  if not key then redis.call('SET', KEYS[1], ARGV[1]) end
end
redis.call('SET', KEYS[2], ARGV[3], 'EX', ARGV[4])
redis.call('DEL', KEYS[4])
return 1`)

func (g *mcpPhoneGate) savePairing(c fiber.Ctx, secret string) error {
	var input struct {
		PublicKey      string `json:"public_key"`
		Nonce          string `json:"nonce"`
		Signature      string `json:"signature"`
		EnrollmentCode string `json:"enrollment_code"`
	}
	if json.Unmarshal(c.Body(), &input) != nil {
		return fiber.ErrBadRequest
	}
	canEnroll := "0"
	if input.PublicKey == "" {
		if g.requireSignatures {
			return fiber.ErrForbidden
		}
	} else {
		if !verifyMCPPhoneSignature(input.PublicKey, "pair", input.PublicKey, input.Nonce, true, input.Signature) {
			return fiber.ErrForbidden
		}
		if mcpPhoneBytes(input.EnrollmentCode, 32) != nil &&
			subtle.ConstantTimeCompare([]byte(g.enrollmentHash), []byte(mcpOAuthHash(input.EnrollmentCode))) == 1 {
			canEnroll = "1"
		}
	}
	prefix := g.prefix()
	paired, err := mcpPhonePair.Run(c.Context(), g.server.Login.Redis,
		[]string{prefix + "public-key", prefix + "device", prefix + "pair:" + input.Nonce, prefix + "apns-token"},
		input.PublicKey, canEnroll, mcpOAuthHash(secret), int(mcpPhoneDeviceTTL.Seconds())).Int()
	if err != nil {
		return fiber.ErrServiceUnavailable
	}
	if paired != 1 {
		return fiber.ErrForbidden
	}
	return nil
}
