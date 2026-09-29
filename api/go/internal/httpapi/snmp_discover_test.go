package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/amidaware/tacticalrmm/api/go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSNMPDiscoverValidation(t *testing.T) {
	for _, body := range []string{`{"site":1}`, `{"site":"1.0","port":65535,"probe_agent":null,"community":42}`} {
		var input map[string]json.RawMessage
		_ = json.Unmarshal([]byte(body), &input)
		if _, err := parseSNMPDiscoverConnection(input); err != nil {
			t.Fatal(err)
		}
	}
	for _, community := range []string{"-flag", "{{global.secret}}", "bad}}", "line\nbreak", "line\rbreak", "nul\x00value"} {
		if validateSNMPDiscoverCommunity(community) == nil {
			t.Fatal("unsafe argument accepted")
		}
	}
	for _, tt := range []struct {
		raw, want string
		valid     bool
	}{
		{`true`, "True", true}, {`false`, "", false}, {`0`, "", false}, {`0.0`, "", false}, {`[]`, "", false}, {`{}`, "", false},
		{`"  switch.example.  "`, "switch.example.", true}, {`"2001:db8::1"`, "2001:db8::1", true},
		{`"--scan"`, "", false}, {`"{{global.secret}}"`, "", false}, {`"bad host"`, "", false},
	} {
		actual, err := snmpDiscoverHost(json.RawMessage(tt.raw))
		if (err == nil) != tt.valid || actual != tt.want {
			t.Errorf("host %s: %q %v", tt.raw, actual, err)
		}
	}
}

func TestSNMPDiscoverRedaction(t *testing.T) {
	secret := "sëcret\"key"
	value := map[string]any{secret: []any{"prefix " + secret, map[string]any{"stdout": `{"nested":"s\u00ebcret\"key"}`}}}
	safe, _ := redactSNMPDiscovery(value, secret, 0)
	encoded, err := json.Marshal(safe)
	if err != nil || strings.Contains(string(encoded), "sëcret") || strings.Contains(string(encoded), `s\\u00ebcret`) {
		t.Fatal("secret escaped redaction")
	}
	if !strings.Contains(string(encoded), "[redacted]") {
		t.Fatal("redaction missing")
	}
	if _, ok := value[secret]; !ok {
		t.Fatal("original reply mutated")
	}
	for _, tt := range []struct {
		reply  any
		status int
		want   any
	}{
		{"timeout", 400, "the probe agent Probe did not answer in time"},
		{"natsdown", 400, "the agent cannot be reached right now"},
		{"other", 400, "unexpected answer from the probe agent"},
		{map[string]any{"retcode": uint64(0), "stdout": `{"x":1}`}, 200, map[string]any{"x": float64(1)}},
		{map[string]any{"retcode": int64(1), "stderr": "bad " + secret}, 400, "the probe failed on Probe: bad [redacted]"},
		{map[string]any{"retcode": int64(0), "stdout": `{"nested":"s\u00ebcret\"key"}`}, 200, map[string]any{"nested": "[redacted]"}},
		{map[string]any{"retcode": uint64(0), "stdout": "not JSON"}, 400, "the probe did not return json"},
	} {
		status, body := snmpDiscoveryResponse(tt.reply, "Probe", secret)
		got, _ := json.Marshal(body)
		want, _ := json.Marshal(tt.want)
		if status != tt.status || string(got) != string(want) {
			t.Fatalf("reply status %d body %s want %d %s", status, got, tt.status, want)
		}
	}
}

func TestSNMPDiscoverFailsClosedWithoutCache(t *testing.T) {
	unavailable := redis.NewClient(&redis.Options{MaxRetries: -1, Dialer: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("local fixture unavailable")
	}})
	defer unavailable.Close()
	for _, cache := range []*redis.Client{nil, unavailable} {
		server := &Server{Cache: cache}
		app := fiber.New()
		app.Post("/", func(c fiber.Ctx) error {
			c.Locals("principal", &accounts.Principal{User: accounts.User{ID: 1}})
			return server.runSNMPDiscovery(c, snmpProvisionAgent{}, "192.0.2.1", snmpDiscoverConnection{Community: "local-only"})
		})
		response, err := app.Test(httptest.NewRequest("POST", "/", nil))
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != 503 {
			t.Fatalf("unavailable cache returned %d", response.StatusCode)
		}
	}
}

func TestSNMPDiscoverPreservesLargeIntegers(t *testing.T) {
	for _, stdout := range []string{`{"counter":18446744073709551615}`, `{"counter":18446744073709551615,"secret":"local-only"}`} {
		status, value := snmpDiscoveryResponse(map[string]any{"retcode": uint64(0), "stdout": stdout}, "Probe", "local-only")
		data, err := json.Marshal(value)
		if status != 200 || err != nil || !strings.Contains(string(data), "18446744073709551615") {
			t.Fatal("large counter changed")
		}
		safe, _ := redactSNMPDiscovery(map[string]any{"stdout": stdout}, "local-only", 0)
		data, err = json.Marshal(safe)
		if err != nil || !strings.Contains(string(data), "18446744073709551615") || strings.Contains(string(data), "local-only") {
			t.Fatal("audit counter changed or secret retained")
		}
	}
	if _, err := decodeSNMPDiscoveryJSON(`{} {}`); err == nil {
		t.Fatal("multiple JSON values accepted")
	}
}
