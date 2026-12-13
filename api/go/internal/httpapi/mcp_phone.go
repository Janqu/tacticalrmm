package httpapi

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
)

const mcpPhoneCookie = "__Host-qdt-mcp-phone"
const mcpPhoneDeviceTTL = 90 * 24 * time.Hour

// mcpPhoneTrustTTL is how long one OAuth connection may call tools without a
// per-call review after the owner chose that on the phone.
// ponytail: one trusted connection per owner; a second choice replaces the first.
const mcpPhoneTrustTTL = 10 * time.Minute

// mcpPhoneWait is a var so tests can shorten it.
var mcpPhoneWait = 15 * time.Second

type mcpPhoneGate struct {
	server            *Server
	owner             int64
	page              string
	requireSignatures bool
	enrollmentHash    string
	apns              *apnsSender
}

func mcpPhoneOwnerAllowed(userID int64) bool {
	owner := os.Getenv("QDT_MCP_PHONE_USER_ID")
	return (owner == "" && os.Getenv("QDT_MCP_PHONE_URL") == "") || owner == strconv.FormatInt(userID, 10)
}

func mcpPhoneSignaturesRequired() bool {
	return os.Getenv("QDT_MCP_PHONE_ENROLLMENT_SHA256") != "" || os.Getenv("QDT_MCP_PHONE_REQUIRE_SIGNATURES") == "true"
}

func (s *Server) registerMCPPhone(app *fiber.App) *mcpPhoneGate {
	page, owner := os.Getenv("QDT_MCP_PHONE_URL"), os.Getenv("QDT_MCP_PHONE_USER_ID")
	if page == "" && owner == "" {
		return nil
	}
	g := &mcpPhoneGate{server: s}
	u, err := url.Parse(page)
	id, idErr := strconv.ParseInt(owner, 10, 64)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		u.Path != "/mcp/approvals" || idErr != nil || id < 1 {
		return g
	}
	g.owner, g.page = id, page
	g.enrollmentHash = os.Getenv("QDT_MCP_PHONE_ENROLLMENT_SHA256")
	g.requireSignatures = mcpPhoneSignaturesRequired()
	if g.apns, err = newAPNSSender(); err != nil && s.Logger != nil {
		s.Logger.Error("MCP phone APNs disabled", "error", err)
	}
	origin := u.Scheme + "://" + u.Host
	group := app.Group("/accounts/mcp-approvals", s.mcpLimitRate("phone-ip", 150, time.Minute, mcpRateIP), func(c fiber.Ctx) error {
		c.Set("Cache-Control", "no-store")
		c.Set("Referrer-Policy", "no-referrer")
		if c.Get("Origin") != origin {
			return fiber.ErrForbidden
		}
		if len(c.Body()) > 4096 {
			return fiber.ErrRequestEntityTooLarge
		}
		return c.Next()
	}, s.tokenAuthentication, func(c fiber.Ctx) error {
		p := principal(c)
		if !mcpRoleAllows(p, true) || p.User.ID != g.owner {
			return fiber.ErrForbidden
		}
		if s.Login.Redis == nil {
			return fiber.ErrServiceUnavailable
		}
		return c.Next()
	}, s.mcpLimitRate("phone-owner", 120, time.Minute, mcpRateOwner))
	decisions := s.mcpLimitRate("phone-decisions", 24, time.Minute, mcpRateOwner)
	group.Get("/", g.list)
	group.Post("/pair/challenge/", decisions, g.pairChallenge)
	group.Post("/pair/", s.loginThrottle, g.pair)
	group.Post("/apns-token/", decisions, g.registerAPNSToken)
	group.Get("/history/", g.history)
	group.Delete("/trust/", g.endTrust)
	group.Post("/:id/", decisions, g.recorded("tool", g.decide))
	group.Get("/flows/", g.flowApprovals)
	group.Post("/flows/:id/", decisions, g.recorded("flow", g.decideFlow))
	return g
}

func (g *mcpPhoneGate) prefix() string { return fmt.Sprintf("qdt:mcp:phone:{%d}:", g.owner) }

func (g *mcpPhoneGate) pair(c fiber.Ctx) error {
	if err := requireAccountReauthentication(g.server.DB.WithContext(c.Context()), c); err != nil {
		return err
	}
	secret := mcpOAuthRandom()
	if err := g.savePairing(c, secret); err != nil {
		return err
	}
	c.Cookie(&fiber.Cookie{Name: mcpPhoneCookie, Value: secret, Path: "/", Secure: true, HTTPOnly: true,
		SameSite: "Strict", MaxAge: int(mcpPhoneDeviceTTL.Seconds())})
	return c.SendStatus(fiber.StatusNoContent)
}

// Redis holds the request only until expiry. The first exact retry after approval
// atomically consumes it before any REST handler runs. A lost result cannot retry it.
var mcpPhoneClaim = redis.NewScript(`
local device = redis.call('GET', KEYS[1])
if not device or (ARGV[6] == 'true' and redis.call('EXISTS', KEYS[4]) == 0) then return 'unpaired' end
if ARGV[8] == 'true' and redis.call('HGET', KEYS[5], 'grant') == ARGV[7] and redis.call('HGET', KEYS[5], 'device') == device then
  if redis.call('HGET', KEYS[3], 'state') == 'approved' then redis.call('HSET', KEYS[3], 'state', 'used') end
  return 'trusted'
end
if redis.call('HGET', KEYS[3], 'device') == device then
  local state = redis.call('HGET', KEYS[3], 'state')
  if state == 'pending' then return 'pending:' .. redis.call('HGET', KEYS[3], 'nonce') end
  if state ~= 'approved' then return state end
  redis.call('HSET', KEYS[3], 'state', 'used')
  return 'dispatch'
end
if ARGV[5] == '' then return 'closed' end
local now = tonumber(redis.call('TIME')[1])
redis.call('ZREMRANGEBYSCORE', KEYS[2], '-inf', now)
if not redis.call('ZSCORE', KEYS[2], ARGV[1]) and redis.call('ZCARD', KEYS[2]) >= 16 then
  return 'busy'
end
local expires = now + 180
redis.call('HSET', KEYS[3], 'device', device, 'state', 'pending', 'tool', ARGV[2], 'args', ARGV[3], 'client', ARGV[4], 'nonce', ARGV[5], 'grant', ARGV[7], 'expires', expires, 'request_context', ARGV[9])
redis.call('EXPIREAT', KEYS[3], expires)
redis.call('ZADD', KEYS[2], expires, ARGV[1])
redis.call('EXPIRE', KEYS[2], 185)
return 'pending:' .. ARGV[5]`)

// mcpApprovalID hashes the complete arguments (json.Marshal sorts map keys), so
// two calls that share the shortened review summary never share an approval.
func mcpApprovalID(grant, tool string, args map[string]any) (string, error) {
	canonical, err := json.Marshal(args)
	if err != nil {
		return "", err
	}
	return mcpOAuthHash(grant + "\x00" + tool + "\x00" + string(canonical)), nil
}

func (g *mcpPhoneGate) checkTool(ctx context.Context, credential, tool string, args map[string]any) error {
	if g.page == "" || g.server.Login.Redis == nil {
		return errors.New("Phone approval is unavailable")
	}
	p, grant, err := g.server.mcpOAuthToolIdentity(ctx, credential)
	if err != nil || !mcpRoleAllows(p, true) || p.User.ID != g.owner {
		return errors.New("Phone approval requires the authorized owner's OAuth connection")
	}
	// The phone shows shortened file contents; the approval binds the full call.
	payload, err := json.Marshal(mcpReviewArgs(args))
	if err != nil || len(payload) > 32768 {
		return errors.New("Tool arguments exceed the phone review limit")
	}
	var client mcpOAuthClient
	if err := g.server.DB.WithContext(ctx).Select("name").Where("id = ?", grant.ClientID).Take(&client).Error; err != nil {
		return errors.New("Could not verify the OAuth client")
	}
	origin, _ := ctx.Value(mcpOriginKey{}).(string)
	contextFields := map[string]string{"request_user": p.User.Username, "source_ip": origin}
	if id, ok := args["agent_id"].(string); ok && id != "" && p.Can("can_list_agents") {
		var target struct{ Hostname, PublicIP, LoggedInUsername string }
		query := g.server.DB.WithContext(ctx).Table("agents_agent a").Joins("JOIN clients_site s ON s.id=a.site_id").Where("a.agent_id=?", id)
		if err := agentScopeFor(query, p).Select("a.hostname, COALESCE(a.public_ip::text,'') AS public_ip, COALESCE(a.logged_in_username,'') AS logged_in_username").Take(&target).Error; err == nil {
			contextFields["target_hostname"] = target.Hostname
			contextFields["target_ip"] = target.PublicIP
			contextFields["target_user"] = target.LoggedInUsername
		}
	}
	details, err := json.Marshal(contextFields)
	if err != nil {
		return errors.New("Phone approval context unavailable")
	}
	id, err := mcpApprovalID(grant.ID, tool, args)
	if err != nil {
		return errors.New("Tool arguments exceed the phone review limit")
	}
	prefix := g.prefix()
	keys := []string{prefix + "device", prefix + "requests", prefix + "request:" + id, prefix + "public-key", prefix + "trust"}
	fresh := mcpOAuthRandom()
	// Scheduling a flow run always gets its own review, also inside a trust window.
	claim := func(nonce string) (string, error) {
		return mcpPhoneClaim.Run(ctx, g.server.Login.Redis, keys, id, tool, string(payload), client.Name, nonce,
			strconv.FormatBool(g.requireSignatures), grant.ID, strconv.FormatBool(tool != "schedule_flow_run"), string(details)).Text()
	}
	state, err := claim(fresh)
	if err != nil {
		return errors.New("Phone approval is unavailable")
	}
	if nonce, waiting := strings.CutPrefix(state, "pending:"); waiting && len(nonce) == 43 {
		if nonce == fresh {
			g.notify(ctx, tool, client.Name)
		}
		// Hold the call briefly so a quick phone decision needs no retry.
		for deadline := time.Now().Add(mcpPhoneWait); state == "pending:"+nonce && time.Now().Before(deadline); {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
			state, err = claim("")
			if err != nil {
				return errors.New("Phone approval is unavailable")
			}
		}
	}
	if nonce, waiting := strings.CutPrefix(state, "pending:"); waiting && len(nonce) == 43 {
		return fmt.Errorf("Phone approval pending (%s). Ask the owner to review it at %s. After approval, repeat this exact tool call once", nonce[:12], g.page)
	}
	switch state {
	case "dispatch":
		return nil
	case "trusted":
		g.record(ctx, mcpPhoneHistoryEntry{Kind: "trusted", Tool: tool, Client: client.Name, Allowed: true, DecidedAt: time.Now().Unix()})
		if g.server.Logger != nil {
			g.server.Logger.Info("MCP phone trusted call", "owner_id", g.owner, "tool", tool, "client", client.Name)
		}
		return nil
	case "unpaired":
		return fmt.Errorf("Pair your phone at %s before requesting a tool call", g.page)
	case "denied":
		return errors.New("The owner denied this request")
	case "used":
		return errors.New("This approval was already used. Check the original outcome before requesting the same action again")
	case "closed":
		return errors.New("Phone approval expired or the device session changed. Request a new approval")
	default:
		return errors.New("Phone approval queue is full. Existing requests expire after three minutes")
	}
}

// notify pushes a new request to the owner's registered devices. Arguments stay
// out of the notification; the app shows them only after opening the approval list.
// ponytail: best-effort direct send without the alert queue; requests expire after three minutes anyway.
func (g *mcpPhoneGate) notify(ctx context.Context, tool, client string) {
	if g.notifyAPNS(ctx, tool, client) {
		return
	}
	s := g.server
	if !s.PushDeliveriesEnabled || s.PushSender == nil {
		return
	}
	var tokens []string
	if err := s.DB.WithContext(ctx).Table("agents_pushtoken").Where("user_id = ?", g.owner).Pluck("token", &tokens).Error; err != nil || len(tokens) == 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		for _, token := range tokens {
			err := s.PushSender.SendData(ctx, token, "MCP-Freigabe", client+" möchte "+tool+" ausführen",
				map[string]string{"type": "mcp_flow_approval"})
			if err != nil && s.Logger != nil {
				s.Logger.Warn("MCP phone push failed", "owner_id", g.owner, "error", err)
			}
		}
	}()
}

var mcpPhoneList = redis.NewScript(`
if redis.call('GET', KEYS[1]) ~= ARGV[1] then return '' end
local rows = {}
for _, id in ipairs(redis.call('ZRANGE', KEYS[2], 0, 15)) do
  local row = redis.call('HMGET', ARGV[2] .. id, 'state', 'device', 'tool', 'args', 'client', 'expires', 'nonce', 'request_context')
  if row[1] == 'pending' and row[2] == ARGV[1] then
    rows[#rows + 1] = {id=id, tool=row[3], arguments=row[4], client=row[5], expires_at=tonumber(row[6]), nonce=row[7], request_context=row[8] and cjson.decode(row[8]) or nil}
  end
end
if #rows == 0 then return '[]' end
return cjson.encode(rows)`)

func (g *mcpPhoneGate) list(c fiber.Ctx) error {
	key, err := g.signingKey(c)
	if err != nil {
		return err
	}
	data := fiber.Map{"paired": false, "signature_required": g.requireSignatures || key != "", "device_enrolled": key != ""}
	if g.requireSignatures && key == "" {
		return c.JSON(data)
	}
	prefix := g.prefix()
	result, err := mcpPhoneList.Run(c.Context(), g.server.Login.Redis, []string{prefix + "device", prefix + "requests"},
		mcpOAuthHash(c.Cookies(mcpPhoneCookie)), prefix+"request:").Text()
	if err != nil {
		return fiber.ErrServiceUnavailable
	}
	if result != "" {
		data["paired"] = true
		data["requests"] = json.RawMessage(result)
		trust, _ := g.server.Login.Redis.HMGet(c.Context(), prefix+"trust", "device", "client").Result()
		if len(trust) == 2 && trust[0] == any(mcpOAuthHash(c.Cookies(mcpPhoneCookie))) {
			if left := g.server.Login.Redis.TTL(c.Context(), prefix+"trust").Val(); left > 0 {
				data["trust"] = fiber.Map{"client": trust[1], "expires_at": time.Now().Add(left).Unix()}
			}
		}
	}
	return c.JSON(data)
}

// endTrust closes the trust window early. Only the paired phone may do so.
func (g *mcpPhoneGate) endTrust(c fiber.Ctx) error {
	prefix := g.prefix()
	device, err := g.server.Login.Redis.Get(c.Context(), prefix+"device").Result()
	if err != nil || device != mcpOAuthHash(c.Cookies(mcpPhoneCookie)) {
		return fiber.ErrForbidden
	}
	if err := g.server.Login.Redis.Del(c.Context(), prefix+"trust").Err(); err != nil {
		return fiber.ErrServiceUnavailable
	}
	if g.server.Logger != nil {
		g.server.Logger.Info("MCP phone trust ended", "owner_id", g.owner)
	}
	return c.SendStatus(fiber.StatusNoContent)
}

var mcpPhoneDecide = redis.NewScript(`
if redis.call('GET', KEYS[1]) ~= ARGV[1] then return 'unpaired' end
if (redis.call('GET', KEYS[3]) or '') ~= ARGV[4] then return 'unpaired' end
local row = redis.call('HMGET', KEYS[2], 'state', 'device', 'tool', 'nonce', 'grant', 'client')
if row[1] ~= 'pending' or row[2] ~= ARGV[1] or row[4] ~= ARGV[3] then return 'closed' end
if ARGV[5] ~= '' then
  if not row[5] then return 'closed' end
  redis.call('DEL', KEYS[4])
  redis.call('HSET', KEYS[4], 'device', ARGV[1], 'grant', row[5], 'client', row[6] or '')
  redis.call('EXPIRE', KEYS[4], ARGV[5])
end
redis.call('HSET', KEYS[2], 'state', ARGV[2])
redis.call('HDEL', KEYS[2], 'args')
return row[3]`)

func (g *mcpPhoneGate) decide(c fiber.Ctx) error {
	id := c.Params("id")
	if _, err := hex.DecodeString(id); len(id) != 64 || err != nil || strings.ToLower(id) != id {
		return fiber.ErrNotFound
	}
	var input mcpPhoneDecision
	if json.Unmarshal(c.Body(), &input) != nil || input.Allow == nil || len(input.Nonce) != 43 {
		return fiber.ErrBadRequest
	}
	key, err := g.signingKey(c)
	if err != nil {
		return err
	}
	// The device signs "trust" instead of "tool", so a single approval cannot be replayed as a window.
	kind, trust := "tool", ""
	if input.Trust {
		if !*input.Allow {
			return fiber.ErrBadRequest
		}
		kind, trust = "trust", strconv.Itoa(int(mcpPhoneTrustTTL.Seconds()))
	}
	if !g.allowDecision(key, kind, id, input) {
		return fiber.ErrForbidden
	}
	state := "denied"
	if *input.Allow {
		state = "approved"
	}
	prefix := g.prefix()
	tool, err := mcpPhoneDecide.Run(c.Context(), g.server.Login.Redis, []string{prefix + "device", prefix + "request:" + id, prefix + "public-key", prefix + "trust"},
		mcpOAuthHash(c.Cookies(mcpPhoneCookie)), state, input.Nonce, key, trust).Text()
	if err != nil {
		return fiber.ErrServiceUnavailable
	}
	switch tool {
	case "unpaired":
		return fiber.ErrForbidden
	case "closed":
		return fiber.ErrConflict
	}
	if g.server.Logger != nil {
		g.server.Logger.Info("MCP phone decision", "owner_id", g.owner, "request", input.Nonce[:12], "tool", tool, "decision", state, "trust", input.Trust)
	}
	return c.SendStatus(fiber.StatusNoContent)
}
