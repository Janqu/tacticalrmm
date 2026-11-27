package httpapi

import (
	"context"
	"errors"
	"net/netip"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/limiter"
	"github.com/redis/go-redis/v9"
)

// loginIP uses the first address written by the trusted ingress. Group IPv6
// privacy addresses so rotating them within one subnet keeps the same quota.
func mcpRateIP(c fiber.Ctx) string {
	ip, err := netip.ParseAddr(loginIP(c))
	if err != nil {
		return "unknown"
	}
	ip = ip.Unmap()
	if ip.Is6() {
		return netip.PrefixFrom(ip, 64).Masked().String()
	}
	return ip.String()
}

func (s *Server) mcpLimitRate(scope string, max int, period time.Duration, identity func(fiber.Ctx) string) fiber.Handler {
	limited := func(c fiber.Ctx) error {
		c.Set("Cache-Control", "no-store")
		return c.Status(fiber.StatusTooManyRequests).JSON(fiber.Map{"error": "rate_limit_exceeded"})
	}
	if s.Login.Redis == nil {
		return limiter.New(limiter.Config{Max: max, Expiration: period, KeyGenerator: identity,
			LimiterMiddleware: &limiter.SlidingWindow{}, LimitReached: limited})
	}
	prefix := "qdt:mcp:rate:" + mcpOAuthHash(s.mcpOAuthIssuer()) + ":" + scope + ":"
	seconds := int(period / time.Second)
	return func(c fiber.Ctx) error {
		key := prefix + mcpOAuthHash(identity(c))
		wait, err := loginThrottleScript.Run(c.Context(), s.Login.Redis, []string{key}, seconds, max).Int()
		if err != nil {
			c.Set("Cache-Control", "no-store")
			return fiber.ErrServiceUnavailable
		}
		if wait > 0 {
			c.Set("Retry-After", strconv.Itoa(wait))
			return limited(c)
		}
		return c.Next()
	}
}

func mcpRateOwner(c fiber.Ctx) string { return strconv.FormatInt(principal(c).User.ID, 10) }

const (
	mcpPhoneConcurrent  = 4
	mcpPhoneSlotTimeout = 25 * time.Second
	mcpPhoneSlotLease   = 45 * time.Second
)

// Leases expire after a worker exits unexpectedly, and release only its own slot.
var mcpPhoneSlotScript = redis.NewScript(`
local now = tonumber(redis.call('TIME')[1])
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now)
if redis.call('ZCARD', KEYS[1]) >= tonumber(ARGV[2]) then return 0 end
redis.call('ZADD', KEYS[1], now + tonumber(ARGV[3]), ARGV[1])
redis.call('EXPIRE', KEYS[1], ARGV[3])
return 1`)

func (s *Server) acquireMCPPhoneSlot(ctx context.Context, owner int64) (func(), error) {
	if s.Login.Redis == nil {
		return nil, errors.New("Phone approval is unavailable")
	}
	key := "qdt:mcp:waiting:" + mcpOAuthHash(s.mcpOAuthIssuer()) + ":" + strconv.FormatInt(owner, 10)
	token := mcpOAuthRandom()
	acquired, err := mcpPhoneSlotScript.Run(ctx, s.Login.Redis, []string{key}, token, mcpPhoneConcurrent, int(mcpPhoneSlotLease/time.Second)).Bool()
	if err != nil {
		return nil, errors.New("Phone approval is unavailable")
	}
	if !acquired {
		return nil, errors.New("Too many MCP calls waiting for phone approval; retry shortly")
	}
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		// A failed release leaves the lease in place only until it expires.
		_ = s.Login.Redis.ZRem(ctx, key, token).Err()
	}, nil
}
