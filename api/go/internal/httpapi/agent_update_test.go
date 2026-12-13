package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/pep440"
	"github.com/gofiber/fiber/v3"
)

func TestManualAgentUpdateRoute(t *testing.T) {
	app := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), Config{})
	res, err := app.Test(httptest.NewRequest("POST", "/agents/update/", strings.NewReader(`{"agent_ids":[]}`)))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 401 {
		t.Fatalf("update route: HTTP %d, want 401", res.StatusCode)
	}
}

func TestManualAgentUpdateVersions(t *testing.T) {
	for _, tc := range []struct {
		current string
		older   bool
	}{
		{"2.10.9", true}, {"2.11.1", true}, {"2.11.1-qdt5", true},
		{"2.11.1-qdt6", false}, {"2.11.1-qdt8", false}, {"2.11.1-qdt10", false},
		{"2.12.0", false}, {"2.11.2", false}, {"", false}, {"2.11.1-unknown", false},
		{"2.11.1-qdt999999999999999999999999999", false},
	} {
		if got := agentUpdateOlder(tc.current, "2.11.1-qdt6"); got != tc.older {
			t.Errorf("%s: older=%v", tc.current, got)
		}
	}
	if agentUpdateOlder("2.11.1-qdt1", "2.11.1") {
		t.Fatal("QDT build downgraded to upstream")
	}
}

func TestAgentCompatibilityVersion(t *testing.T) {
	minimum, _ := agentCompatibilityVersion("1.3.0")
	for _, raw := range []string{"2.11.1", "2.11.1-qdt4", " 02.011.001-qdt04 "} {
		version, err := agentCompatibilityVersion(raw)
		if err != nil || pep440.Compare(version, minimum) < 0 {
			t.Fatal(raw, err)
		}
	}
	for _, raw := range []string{"unknown", "2.11.1-qdt", "2.11.1-qdt18446744073709551616"} {
		if _, err := agentCompatibilityVersion(raw); err == nil {
			t.Fatal("accepted", raw)
		}
	}
}

func TestManualAgentUpdatePostgres(t *testing.T) {
	db := wolTestDB(t)
	for _, query := range []string{
		`ALTER TABLE agents_agent ADD COLUMN version text DEFAULT '2.10.0', ADD COLUMN goarch text DEFAULT 'amd64', ADD COLUMN plat text DEFAULT 'windows'`,
		`CREATE TABLE logs_pendingaction(id bigserial PRIMARY KEY,agent_id bigint,entry_time timestamptz,action_type text,status text,details jsonb)`,
	} {
		if err := db.Exec(query).Error; err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{DB: db, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), LatestAgentVersion: "2.11.1-qdt6", AgentArtifactBaseURL: "https://rmm.example/2.11.1-qdt6/"}
	p := &accounts.Principal{User: accounts.User{ID: 9}, Role: &accounts.Role{ID: 7, CanUpdateAgents: true}}
	calls := 0
	var deliveryErr error
	var manifestErr error
	var sent map[string]string
	publish := func(_ context.Context, subject string, payload map[string]any, _ time.Duration) error {
		calls++
		if subject != "agent-visible" || payload["func"] != "agentupdate" {
			t.Fatalf("wrong dispatch: %s %v", subject, payload)
		}
		sent = payload["payload"].(map[string]string)
		return deliveryErr
	}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Post("/agents/update/", func(c fiber.Ctx) error { c.Locals("principal", p); return c.Next() }, require("can_update_agents"), func(c fiber.Ctx) error {
		return s.agentUpdateWithPublisher(c, publish, func(context.Context, string, string) (map[string]string, error) {
			if manifestErr != nil {
				return nil, manifestErr
			}
			return map[string]string{"tacticalagent-v2.11.1-qdt6-windows-amd64.exe": strings.Repeat("a", 64), "qdt-rmm-agent-linux-amd64": strings.Repeat("b", 64),
				agentSignatureKeyPrefix + "tacticalagent-v2.11.1-qdt6-windows-amd64.exe": "c2lnbmF0dXJl"}, nil
		})
	})
	request := func(body string, status int) map[string]int {
		t.Helper()
		req := httptest.NewRequest("POST", "/agents/update/", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != status {
			t.Fatalf("HTTP %d want %d: %s", res.StatusCode, status, b)
		}
		var result map[string]int
		if status == 200 {
			if err := json.Unmarshal(b, &result); err != nil {
				t.Fatal(err)
			}
		}
		return result
	}
	const selection = `{"agent_ids":["agent-visible","agent-visible","agent-hidden"]}`
	p.Role.CanUpdateAgents = false
	request(selection, 403)
	p.Role.CanUpdateAgents = true
	request(`{"agent_ids":["agent-visible"],"version":"../../bad"}`, 400)
	request(`{"agent_ids":"agent-visible"}`, 400)
	request(`{"agent_ids":[]}`, 200)
	s.AgentArtifactBaseURL = "http://rmm.example/files"
	request(selection, 503)
	s.AgentArtifactBaseURL = "https://rmm.example/2.11.1-qdt6/"
	if calls != 0 {
		t.Fatal("invalid request dispatched")
	}
	manifestErr = errors.New("unavailable manifest")
	request(selection, 503)
	manifestErr = nil
	if calls != 0 {
		t.Fatal("unverified package dispatched")
	}
	if got := request(selection, 200); got["queued"] != 1 {
		t.Fatalf("queue: %v", got)
	}
	if calls != 1 || sent["sha256"] != strings.Repeat("a", 64) || sent["signature"] != "c2lnbmF0dXJl" || sent["inno"] != "tacticalagent-v2.11.1-qdt6-windows-amd64.exe" || sent["url"] != "https://rmm.example/2.11.1-qdt6/"+sent["inno"] {
		t.Fatalf("wrong Windows installer: %v", sent)
	}
	if got := request(selection, 200); got["queued"] != 0 || got["skipped"] != 1 || calls != 1 {
		t.Fatal("duplicate update published")
	}
	var count int64
	if err := db.Table("logs_pendingaction").Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("pending rows: %d %v", count, err)
	}
	for _, version := range []string{"2.11.1-qdt6", "2.11.1-qdt8", "2.12.0", "unknown"} {
		if err := db.Exec("DELETE FROM logs_pendingaction").Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Exec("UPDATE agents_agent SET version=? WHERE id=21", version).Error; err != nil {
			t.Fatal(err)
		}
		if got := request(selection, 200); got["queued"] != 0 || calls != 1 {
			t.Fatalf("updated %s", version)
		}
	}
	if err := db.Exec("UPDATE agents_agent SET version='2.11.1-qdt5',plat='linux' WHERE id=21").Error; err != nil {
		t.Fatal(err)
	}
	deliveryErr = errors.New("ambiguous delivery")
	if got := request(selection, 200); got["queued"] != 1 || got["deferred"] != 1 {
		t.Fatalf("unconfirmed delivery was not retained: %v", got)
	}
	if sent["url"] != "https://rmm.example/2.11.1-qdt6/qdt-rmm-agent-linux-amd64" {
		t.Fatalf("wrong Linux payload: %v", sent)
	}
	request(selection, 200)
	if calls != 2 {
		t.Fatal("ambiguous update retried")
	}
	if err := db.Table("logs_pendingaction").Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("claim not retained: %d %v", count, err)
	}
}
