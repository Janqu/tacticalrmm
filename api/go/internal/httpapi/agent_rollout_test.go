package httpapi

import (
	"context"
	"errors"
	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRolloutWavesAndHealth(t *testing.T) {
	now := time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC)
	p := &agentRollout{Version: "2.11.1-qdt11", Status: "running", BatchSize: 1, SoakMinutes: 5, Targets: []rolloutTarget{{ID: 1, Canary: true, State: "waiting"}, {ID: 2, State: "waiting"}, {ID: 3, State: "waiting"}}}
	if batch := nextRolloutBatch(p); len(batch) != 1 || batch[0] != 0 {
		t.Fatalf("canary: %v", batch)
	}
	p.Wave = 1
	p.Targets[0].State = "observing"
	p.Targets[0].DispatchedAt = &now
	deadline := now.Add(time.Hour)
	p.Targets[0].Deadline = &deadline
	if len(nextRolloutBatch(p)) != 0 {
		t.Fatal("advanced before observation")
	}
	seen := now.Add(time.Minute)
	agents := map[int64]scheduledAgent{1: {ID: 1, Version: p.Version, LastSeen: &seen}}
	observeRollout(p, agents, seen)
	if p.Targets[0].State != "observing" {
		t.Fatal("accepted first heartbeat")
	}
	later := seen.Add(6 * time.Minute)
	observeRollout(p, agents, later)
	if p.Targets[0].HealthySince != nil {
		t.Fatal("stale heartbeat kept observation")
	}
	agents[1] = scheduledAgent{ID: 1, Version: p.Version, LastSeen: &later}
	observeRollout(p, agents, later)
	final := later.Add(5 * time.Minute)
	agents[1] = scheduledAgent{ID: 1, Version: p.Version, LastSeen: &final}
	observeRollout(p, agents, final)
	if p.Targets[0].State != "healthy" {
		t.Fatal("fresh stable check-ins not accepted")
	}
	if batch := nextRolloutBatch(p); len(batch) != 1 || batch[0] != 1 {
		t.Fatalf("batch: %v", batch)
	}
	observeRollout(p, agents, final.Add(6*time.Minute))
	if p.Status != "paused" || len(nextRolloutBatch(p)) != 0 {
		t.Fatal("regression did not pause")
	}
}
func TestRolloutTimeoutAndValidation(t *testing.T) {
	now := time.Now().UTC()
	deadline := now.Add(time.Minute)
	p := &agentRollout{Version: "2.11.1-qdt11", Status: "running", Targets: []rolloutTarget{{ID: 1, State: "observing", DispatchedAt: &now, Deadline: &deadline}}}
	observeRollout(p, map[int64]scheduledAgent{1: {ID: 1, Version: "2.11.1-qdt10", LastSeen: &deadline}}, deadline)
	if p.Status != "paused" {
		t.Fatal("timeout did not pause")
	}
	valid := rolloutRequest{AgentIDs: []string{"a", "b"}, CanaryIDs: []string{"a"}, BatchSize: 1, SoakMinutes: 5, TimeoutMinutes: 10}
	if err := validateRolloutRequest(valid); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*rolloutRequest){func(r *rolloutRequest) { r.CanaryIDs = []string{"hidden"} }, func(r *rolloutRequest) { r.AgentIDs = []string{"a", "a"} }, func(r *rolloutRequest) { r.TimeoutMinutes = 5 }, func(r *rolloutRequest) { r.BatchSize = 0 }} {
		v := valid
		mutate(&v)
		if validateRolloutRequest(v) == nil {
			t.Fatal("invalid plan accepted")
		}
	}
}
func TestRolloutRoutesRequireAuthentication(t *testing.T) {
	app := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), Config{})
	for _, method := range []string{"GET", "POST"} {
		res, err := app.Test(httptest.NewRequest(method, "/agents/rollout/", strings.NewReader(`{}`)))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Fatal(res.StatusCode)
		}
	}
}

type rolloutTestBus struct {
	calls int
	fail  bool
}

func (b *rolloutTestBus) Publish(context.Context, string, map[string]any, time.Duration) error {
	b.calls++
	if b.fail {
		return errors.New("lost ack")
	}
	return nil
}
func TestRolloutPostgres(t *testing.T) {
	db := wolTestDB(t)
	if err := db.AutoMigrate(&audit.Entry{}); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`ALTER TABLE agents_agent ADD COLUMN version text DEFAULT '2.11.1-qdt10', ADD COLUMN goarch text DEFAULT 'amd64', ADD COLUMN plat text DEFAULT 'windows', ADD COLUMN overdue_time bigint DEFAULT 60`,
		`CREATE TABLE logs_pendingaction(id bigserial PRIMARY KEY,agent_id bigint,entry_time timestamptz,action_type text,status text,details jsonb)`,
		`CREATE TABLE go_agent_rollout(id integer PRIMARY KEY,state jsonb)`,
		`INSERT INTO go_agent_rollout VALUES(1,NULL)`,
	} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	p := &agentRollout{Version: "2.11.1-qdt11", Status: "running", SoakMinutes: 5, TimeoutMinutes: 30, BatchSize: 1, Targets: []rolloutTarget{
		{ID: 21, AgentID: "agent-visible", OriginalVersion: "2.11.1-qdt10", Canary: true, State: "waiting", Package: map[string]string{"version": "2.11.1-qdt11"}},
		{ID: 22, AgentID: "agent-hidden", OriginalVersion: "2.11.1-qdt10", State: "waiting", Package: map[string]string{"version": "2.11.1-qdt11"}},
	}}
	if err := saveRollout(db, p, now); err != nil {
		t.Fatal(err)
	}
	worker := &Server{DB: db}
	bus := &rolloutTestBus{}
	if stats, err := worker.RunAgentRollout(context.Background(), bus, now, true); err != nil || stats.Due != 1 || bus.calls != 0 {
		t.Fatalf("dry run: %+v %v", stats, err)
	}
	var count int64
	db.Table("logs_pendingaction").Count(&count)
	if count != 0 {
		t.Fatal("dry run wrote claims")
	}
	if stats, err := worker.RunAgentRollout(context.Background(), bus, now, false); err != nil || stats.Published != 1 {
		t.Fatalf("dispatch: %+v %v", stats, err)
	}
	worker.RunAgentRollout(context.Background(), bus, now.Add(time.Minute), false)
	if bus.calls != 1 {
		t.Fatal("resent pending update")
	}
	blocked, err := rolloutBlocksUpdates(db)
	if err != nil || !blocked {
		t.Fatal("legacy path not blocked", err)
	}
	first := now.Add(2 * time.Minute)
	db.Exec("UPDATE agents_agent SET version=?,last_seen=? WHERE id=21", p.Version, first)
	worker.RunAgentRollout(context.Background(), bus, first, false)
	stable := first.Add(5 * time.Minute)
	db.Exec("UPDATE agents_agent SET last_seen=?", stable)
	if stats, err := worker.RunAgentRollout(context.Background(), bus, stable, false); err != nil || stats.Published != 1 {
		t.Fatalf("next wave: %+v %v", stats, err)
	}
	if bus.calls != 2 {
		t.Fatal("second wave not dispatched")
	}
	after := stable.Add(31 * time.Minute)
	if _, err := worker.RunAgentRollout(context.Background(), bus, after, false); err != nil {
		t.Fatal(err)
	}
	stored, err := loadRollout(db, false)
	if err != nil || stored.Status != "paused" {
		t.Fatal("failure not persisted", err)
	}
	worker.RunAgentRollout(context.Background(), bus, after, false)
	if bus.calls != 2 {
		t.Fatal("paused plan dispatched")
	}
}

func TestRolloutControlsPostgres(t *testing.T) {
	db := wolTestDB(t)
	if err := db.AutoMigrate(&audit.Entry{}); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`ALTER TABLE agents_agent ADD COLUMN version text DEFAULT '2.11.1-qdt10', ADD COLUMN goarch text DEFAULT 'amd64', ADD COLUMN plat text DEFAULT 'windows', ADD COLUMN overdue_time bigint DEFAULT 60`,
		`CREATE TABLE logs_pendingaction(id bigserial PRIMARY KEY,agent_id bigint,entry_time timestamptz,action_type text,status text,details jsonb)`,
		`CREATE TABLE go_agent_rollout(id integer PRIMARY KEY,state jsonb)`,
		`INSERT INTO go_agent_rollout VALUES(1,NULL)`,
	} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{DB: db, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), LatestAgentVersion: "2.11.1-qdt11", AgentArtifactBaseURL: "https://release.test/2.11.1-qdt11"}
	principal := &accounts.Principal{User: accounts.User{ID: 1, Username: "rollout-admin", IsSuperuser: true}}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error { c.Locals("principal", principal); return c.Next() })
	loader := func(_ context.Context, base, version string) (map[string]string, error) {
		if !strings.HasSuffix(base, "/"+version) {
			t.Fatal("unversioned manifest")
		}
		return map[string]string{"tacticalagent-v" + version + "-windows-amd64.exe": strings.Repeat("a", 64)}, nil
	}
	app.Post("/create", require("can_update_agents"), rolloutAdmin, func(c fiber.Ctx) error { return s.createAgentRolloutWithManifest(c, loader) })
	app.Post("/control/:action", require("can_update_agents"), rolloutAdmin, s.controlAgentRollout)
	app.Post("/legacy", require("can_update_agents"), func(c fiber.Ctx) error {
		return s.agentUpdateWithPublisher(c, func(context.Context, string, map[string]any, time.Duration) error {
			t.Fatal("manual update bypassed rollout")
			return nil
		}, loader)
	})
	request := func(path, body string, want int) {
		t.Helper()
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s HTTP %d want %d: %s", path, res.StatusCode, want, b)
		}
	}
	body := `{"agent_ids":["agent-visible","agent-hidden"],"canary_ids":["agent-visible"],"fallback_version":"2.11.1-qdt10","batch_size":1,"soak_minutes":5,"timeout_minutes":30}`
	principal.User.IsSuperuser = false
	principal.Role = &accounts.Role{CanUpdateAgents: true}
	request("/create", body, 403)
	principal.User.IsSuperuser = true
	request("/create", body, 201)
	request("/create", body, 409)
	request("/control/pause", `{}`, 200)
	request("/legacy", `{"agent_ids":["agent-visible"]}`, 409)
	request("/control/pause", `{}`, 409)
	request("/control/resume", `{}`, 200)
	bus := &rolloutTestBus{fail: true}
	now := time.Now().UTC()
	if _, err := s.RunAgentRollout(context.Background(), bus, now, false); err == nil {
		t.Fatal("delivery failure hidden")
	}
	p, err := loadRollout(db, false)
	if err != nil || p.Status != "paused" {
		t.Fatal("ambiguous delivery did not persist pause", err)
	}
	if bus.calls != 1 {
		t.Fatal("wrong dispatch count")
	}
	request("/control/rollback", `{}`, 409)
	request("/control/resume", `{}`, 200)
	bus.fail = false
	s.RunAgentRollout(context.Background(), bus, now.Add(time.Minute), false)
	if bus.calls != 1 {
		t.Fatal("resume resent uncertain update")
	}
	db.Exec("UPDATE agents_agent SET version=?,last_seen=? WHERE id=21", p.Version, time.Now().UTC().Add(time.Second))
	request("/control/rollback", `{}`, 200)
	p, err = loadRollout(db, false)
	if err != nil || !p.Rollback || p.Targets[1].State != "excluded" {
		t.Fatal("rollback included untouched agents", err)
	}
	if stats, err := s.RunAgentRollout(context.Background(), bus, time.Now().UTC(), false); err != nil || stats.Published != 1 {
		t.Fatalf("rollback dispatch %+v %v", stats, err)
	}
	p, _ = loadRollout(db, false)
	first := time.Now().UTC().Add(2 * time.Minute)
	db.Exec("UPDATE agents_agent SET version='2.11.1-qdt10',last_seen=? WHERE id=21", first)
	s.RunAgentRollout(context.Background(), bus, first, false)
	stable := first.Add(5 * time.Minute)
	db.Exec("UPDATE agents_agent SET last_seen=? WHERE id=21", stable)
	if _, err := s.RunAgentRollout(context.Background(), bus, stable, false); err != nil {
		t.Fatal(err)
	}
	p, _ = loadRollout(db, false)
	if p.Status != "rolled_back" {
		t.Fatal("fallback did not finish", p.Status)
	}
	blocked, err := rolloutBlocksUpdates(db)
	if err != nil || !blocked {
		t.Fatal("failed release re-enabled after fallback", err)
	}
	if p.Targets[0].Package["version"] != "2.11.1-qdt10" {
		t.Fatal("fallback package not pinned")
	}
	var count int64
	db.Table("logs_auditlog").Count(&count)
	if count < 5 {
		t.Fatal("operator/worker audit missing", count)
	}
}
