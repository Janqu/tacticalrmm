package httpapi

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
)

func TestMCPPhoneApprovalPostgres(t *testing.T) {
	db := accountSecurityDB(t)
	addr := os.Getenv("QDT_SECURITY_TEST_REDIS")
	if addr == "" {
		t.Skip("set QDT_SECURITY_TEST_REDIS to a disposable local Redis address")
	}
	s := securityServer(db)
	s.AgentAPIURL = "https://api.example"
	s.Login.Redis = redis.NewClient(&redis.Options{Addr: addr})
	t.Cleanup(func() { s.Login.Redis.Close() })
	mcpPhoneWait = 0
	t.Setenv("QDT_MCP_PHONE_USER_ID", "1")
	t.Setenv("QDT_MCP_PHONE_URL", "https://web.example/mcp/approvals")
	t.Setenv("QDT_MCP_PUBLIC_URL", "https://mcp.example")
	const publicKeyRedis = "qdt:mcp:phone:{1}:public-key"
	if err := s.Login.Redis.Del(t.Context(), "qdt:mcp:phone:{1}:device", "qdt:mcp:phone:{1}:requests", "qdt:mcp:phone:{1}:trust", "qdt:mcp:phone:{1}:history", publicKeyRedis).Err(); err != nil {
		t.Fatal(err)
	}
	const origin = "https://web.example"
	const phonePath = "/accounts/mcp-approvals/"
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerMCP(app, []string{origin})
	var toolsExecuted int
	app.Get("/agents/", s.authenticate, func(c fiber.Ctx) error {
		toolsExecuted++
		return c.JSON([]any{})
	})
	client := mcpOAuthClient{ID: mcpOAuthRandom(), Name: "Test client", RedirectURIs: json.RawMessage(`["http://127.0.0.1/callback"]`)}
	if err := db.Create(&client).Error; err != nil {
		t.Fatal(err)
	}
	access := func(user int64) string {
		t.Helper()
		grant := mcpOAuthGrant{ID: mcpOAuthRandom(), ClientID: client.ID, UserID: &user, Approved: true, ExpiresAt: time.Now().Add(time.Hour)}
		if err := db.Create(&grant).Error; err != nil {
			t.Fatal(err)
		}
		key := mcpOAuthRandom()
		if err := db.Create(&mcpOAuthToken{Hash: mcpOAuthHash(key), GrantID: grant.ID, Kind: "access", ExpiresAt: grant.ExpiresAt}).Error; err != nil {
			t.Fatal(err)
		}
		return "Bearer " + key
	}
	oauth, otherConnection := access(1), access(1)
	session := "Token " + securitySession(t, db, 1, false)
	otherUser := "Token " + securitySession(t, db, 2, false)
	call := func(method, path, body, auth, from string, cookie *http.Cookie, want int) (string, []*http.Cookie) {
		t.Helper()
		host := "https://api.example"
		if path == "/mcp" {
			host = "https://mcp.example"
		}
		req := httptest.NewRequest(method, host+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", auth)
		req.Header.Set("Origin", from)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res, err := app.Test(req, fiber.TestConfig{Timeout: 10 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != want {
			t.Fatalf("%s %s: got %d (%s), want %d, %v", method, path, res.StatusCode, data, want, err)
		}
		return string(data), res.Cookies()
	}
	tool := func(auth, args string) string {
		t.Helper()
		result, _ := call("POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_agents","arguments":`+args+`}}`, auth, "", nil, 200)
		return result
	}
	call("POST", "/mcp", `{}`, session, "", nil, 401)
	call("GET", phonePath, "", oauth, origin, nil, 401)
	if got := tool(oauth, `{"site_id":7}`); !strings.Contains(got, "Pair your phone") {
		t.Fatal(got)
	}
	// Every TOTP code works once (migration 152); the test reuses the current step.
	freshTOTP := func() string {
		t.Helper()
		if err := db.Exec("UPDATE accounts_user SET totp_last_counter = NULL").Error; err != nil {
			t.Fatal(err)
		}
		return securityCode(securityTOTP)
	}
	pair := func() *http.Cookie {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"current_password": securityPassword, "twofactor": freshTOTP()})
		_, cookies := call("POST", phonePath+"pair/", string(body), session, origin, nil, 204)
		if len(cookies) != 1 || cookies[0].Name != mcpPhoneCookie || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteStrictMode || cookies[0].Domain != "" {
			t.Fatal("phone pairing did not issue a host-only secure cookie")
		}
		return cookies[0]
	}
	phone := pair()
	apnsToken := strings.Repeat("a", 64)
	apnsPayload := `{"token":"` + apnsToken + `"}`
	const apnsPath = phonePath + "apns-token/"
	gate := &mcpPhoneGate{server: s, owner: 1}
	call("POST", apnsPath, apnsPayload, session, origin, nil, 403)
	call("POST", apnsPath, apnsPayload, session, origin, phone, 204)
	if gate.pairedAPNSToken(t.Context()) != apnsToken {
		t.Fatal("APNs registration did not bind the current device")
	}
	const original = `{"site_id":7}`
	if got := tool(oauth, original); !strings.Contains(got, "Phone approval pending") || toolsExecuted != 0 {
		t.Fatal(got)
	}
	pending := func(cookie *http.Cookie, args string) (string, string) {
		t.Helper()
		res, _ := call("GET", phonePath, "", session, origin, cookie, 200)
		var list struct {
			Paired   bool
			Requests []struct{ ID, Tool, Arguments, Client, Nonce string }
		}
		if err := json.Unmarshal([]byte(res), &list); err != nil || !list.Paired || len(list.Requests) != 1 ||
			!strings.Contains(list.Requests[0].Arguments, args) || list.Requests[0].Client != client.Name || list.Requests[0].Tool != "list_agents" {
			t.Fatalf("Unexpected approval list: %s (%v)", res, err)
		}
		return list.Requests[0].ID, list.Requests[0].Nonce
	}
	requestID := func(cookie *http.Cookie) (string, string) {
		t.Helper()
		return pending(cookie, `"site_id":7`)
	}
	id, nonce := requestID(phone)
	decision := phonePath + id + "/"
	approve := `{"allow":true,"nonce":"` + nonce + `"}`
	call("POST", decision, approve, session, "https://other.example", phone, 403)
	call("POST", decision, approve, otherUser, origin, phone, 403)
	call("POST", decision, approve, session, origin, nil, 403)
	call("POST", decision, approve, session, origin, phone, 204)
	call("POST", decision, approve, session, origin, phone, 409)
	if got := tool(oauth, `{"site_id":8}`); !strings.Contains(got, "Phone approval pending") || toolsExecuted != 0 {
		t.Fatal(got)
	}
	if got := tool(otherConnection, original); !strings.Contains(got, "Phone approval pending") || toolsExecuted != 0 {
		t.Fatal(got)
	}
	if got := tool(oauth, original); strings.Contains(got, `"isError":true`) || toolsExecuted != 1 {
		t.Fatal(got)
	}
	if got := tool(oauth, original); !strings.Contains(got, "approval was already used") || toolsExecuted != 1 {
		t.Fatal(got)
	}
	replacement := pair()
	call("POST", apnsPath, apnsPayload, session, origin, phone, 403)
	if gate.pairedAPNSToken(t.Context()) != "" {
		t.Fatal("the previous device is still eligible for APNs notifications")
	}
	if got := tool(oauth, original); !strings.Contains(got, "Phone approval pending") || toolsExecuted != 1 {
		t.Fatal(got)
	}
	call("POST", decision, approve, session, origin, phone, 403)
	call("POST", decision, approve, session, origin, replacement, 409)
	_, replacementNonce := requestID(replacement)
	call("POST", decision, `{"allow":false,"nonce":"`+replacementNonce+`"}`, session, origin, replacement, 204)
	if got := tool(oauth, original); !strings.Contains(got, "owner denied") || toolsExecuted != 1 {
		t.Fatal(got)
	}

	t.Run("trust window", func(t *testing.T) {
		before := toolsExecuted
		defer func() { toolsExecuted = before }()
		ran := func(auth, args string, want int) {
			t.Helper()
			if got := tool(auth, args); strings.Contains(got, `"isError":true`) || toolsExecuted != before+want {
				t.Fatal(got)
			}
		}
		const first = `{"site_id":9}`
		if got := tool(oauth, first); !strings.Contains(got, "Phone approval pending") {
			t.Fatal(got)
		}
		id, nonce := pending(replacement, `"site_id":9`)
		decision := phonePath + id + "/"
		call("POST", decision, `{"allow":false,"trust":true,"nonce":"`+nonce+`"}`, session, origin, replacement, 400)
		call("POST", decision, `{"allow":true,"trust":true,"nonce":"`+nonce+`"}`, session, origin, replacement, 204)
		if res, _ := call("GET", phonePath, "", session, origin, replacement, 200); !strings.Contains(res, `"trust":{"client":"Test client"`) {
			t.Fatal(res)
		}
		ran(oauth, first, 1)
		ran(oauth, `{"site_id":10}`, 2)
		ran(oauth, `{"site_id":10}`, 3)
		if got := tool(otherConnection, `{"site_id":10}`); !strings.Contains(got, "Phone approval pending") || toolsExecuted != before+3 {
			t.Fatal(got)
		}
		call("DELETE", phonePath+"trust/", "", session, origin, phone, 403)
		call("DELETE", phonePath+"trust/", "", session, origin, replacement, 204)
		if got := tool(oauth, first); !strings.Contains(got, "approval was already used") || toolsExecuted != before+3 {
			t.Fatal(got)
		}
		if got := tool(oauth, `{"site_id":11}`); !strings.Contains(got, "Phone approval pending") || toolsExecuted != before+3 {
			t.Fatal(got)
		}
		history, _ := call("GET", phonePath+"history/", "", session, origin, replacement, 200)
		if !strings.Contains(history, `"kind":"trust"`) || strings.Count(history, `"kind":"trusted"`) != 3 {
			t.Fatal(history)
		}
	})

	t.Run("require signed device", func(t *testing.T) {
		activation := mcpOAuthRandom()
		t.Setenv("QDT_MCP_PHONE_REQUIRE_SIGNATURES", "true")
		t.Setenv("QDT_MCP_PHONE_ENROLLMENT_SHA256", mcpOAuthHash(activation))
		app = fiber.New(fiber.Config{ErrorHandler: s.handleError})
		s.registerMCP(app, []string{origin})
		app.Get("/agents/", s.authenticate, func(c fiber.Ctx) error {
			toolsExecuted++
			return c.JSON([]any{})
		})
		t.Cleanup(func() { s.Login.Redis.Del(context.WithoutCancel(t.Context()), publicKeyRedis) })
		if got := tool(oauth, original); !strings.Contains(got, "Pair your phone") || toolsExecuted != 1 {
			t.Fatal(got)
		}
		privateKey, publicKey := testMCPPhoneKey(t)
		var pairRequest map[string]string
		challenge := func() {
			body, _ := json.Marshal(map[string]string{"public_key": publicKey})
			res, _ := call("POST", phonePath+"pair/challenge/", string(body), session, origin, nil, 200)
			var reply struct{ Nonce string }
			if err := json.Unmarshal([]byte(res), &reply); err != nil || mcpPhoneBytes(reply.Nonce, 32) == nil {
				t.Fatalf("pair challenge: %s, %v", res, err)
			}
			pairRequest = map[string]string{
				"current_password": securityPassword, "twofactor": freshTOTP(), "public_key": publicKey,
				"nonce": reply.Nonce, "signature": testMCPPhoneSign(t, privateKey, "pair", publicKey, reply.Nonce, true),
			}
		}
		tryPair := func(data map[string]string, want int) []*http.Cookie {
			body, _ := json.Marshal(data)
			_, cookies := call("POST", phonePath+"pair/", string(body), session, origin, nil, want)
			return cookies
		}
		challenge()
		tryPair(pairRequest, 403)
		pairRequest["enrollment_code"], pairRequest["twofactor"] = activation, freshTOTP()
		signedPhone := tryPair(pairRequest, 204)[0]
		tryPair(pairRequest, 403)
		tryPair(map[string]string{"current_password": securityPassword, "twofactor": freshTOTP()}, 403)
		_, otherKey := testMCPPhoneKey(t)
		foreign, _ := json.Marshal(map[string]string{"public_key": otherKey})
		call("POST", phonePath+"pair/challenge/", string(foreign), session, origin, nil, 403)
		challenge()
		recovered := tryPair(pairRequest, 204)[0]
		if got := tool(oauth, original); !strings.Contains(got, "Phone approval pending") || toolsExecuted != 1 {
			t.Fatal(got)
		}
		id, nonce := requestID(recovered)
		decision := phonePath + id + "/"
		approval := func(signature string, allow bool) string {
			body, _ := json.Marshal(map[string]any{"allow": allow, "nonce": nonce, "signature": signature})
			return string(body)
		}
		signature := testMCPPhoneSign(t, privateKey, "tool", id, nonce, true)
		wrongKind := testMCPPhoneSign(t, privateKey, "flow", id, nonce, true)
		call("POST", decision, approval("", true), session, origin, recovered, 403)
		call("POST", decision, approval(wrongKind, true), session, origin, recovered, 403)
		call("POST", decision, approval(signature, false), session, origin, recovered, 403)
		call("POST", decision, approval(signature, true), session, origin, signedPhone, 403)
		call("POST", decision, approval(signature, true), session, origin, recovered, 204)
		call("POST", decision, approval(signature, true), session, origin, recovered, 409)
		if got := tool(oauth, original); strings.Contains(got, `"isError":true`) || toolsExecuted != 2 {
			t.Fatal(got)
		}
		if got := tool(oauth, `{"site_id":12}`); !strings.Contains(got, "Phone approval pending") {
			t.Fatal(got)
		}
		id, nonce = pending(recovered, `"site_id":12`)
		trust := func(kind string) string {
			body, _ := json.Marshal(map[string]any{"allow": true, "trust": true, "nonce": nonce, "signature": testMCPPhoneSign(t, privateKey, kind, id, nonce, true)})
			return string(body)
		}
		call("POST", phonePath+id+"/", trust("tool"), session, origin, recovered, 403)
		call("POST", phonePath+id+"/", trust("trust"), session, origin, recovered, 204)
		if got := tool(oauth, `{"site_id":13}`); strings.Contains(got, `"isError":true`) || toolsExecuted != 3 {
			t.Fatal(got)
		}
		s.Login.Redis.Del(t.Context(), "qdt:mcp:phone:{1}:trust")
	})
}

func testMCPPhoneKey(t *testing.T) (*ecdsa.PrivateKey, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	publicKey, err := key.PublicKey.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	return key, base64.RawURLEncoding.EncodeToString(publicKey)
}

func testMCPPhoneSign(t *testing.T, key *ecdsa.PrivateKey, kind, id, nonce string, allow bool) string {
	t.Helper()
	digest := sha256.Sum256([]byte("qdt-mcp-phone-v1\n" + kind + "\n" + id + "\n" + nonce + "\n" + strconv.FormatBool(allow)))
	signature, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(signature)
}
