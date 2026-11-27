package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
)

type updateReply struct {
	value any
	err   error
}

func TestAgentUpdateOSCompatible(t *testing.T) {
	for _, tc := range []struct {
		platform, os string
		want         bool
	}{
		{"windows", "Windows Server 2012 R2 Standard, 64 bit (build 9600.21620)", false},
		{"windows", "Windows 7 Professional, 64 bit (build 7601.24519)", false},
		{"windows", "Windows 8.1 (build 9600)", false},
		{"windows", "Windows 10 Pro (build 10240)", true},
		{"windows", "Windows Server 2016 (build 14393.123)", true},
		{"windows", "Windows 11 Pro (build 26200.9711)", true},
		{"windows", "", false},
		{"windows", "Windows Server", false},
		{"linux", "", true},
		{"darwin", "Darwin 27.0.1 arm64", true},
	} {
		if got := agentUpdateOSCompatible(tc.platform, tc.os); got != tc.want {
			t.Errorf("%s %q: %v", tc.platform, tc.os, got)
		}
	}
}

func (r updateReply) Request(context.Context, string, map[string]any, time.Duration) (any, error) {
	return r.value, r.err
}

func TestAgentUpdateRequiresAcceptance(t *testing.T) {
	for _, reply := range []any{"ok", "updaterunning", "already-current", "missing-update-data", nil, map[string]any{"error": "failed"}} {
		err := (acknowledgedAgentUpdate{updateReply{value: reply}}).Publish(t.Context(), "agent", nil, time.Second)
		accepted := reply == "ok" || reply == "updaterunning" || reply == "already-current"
		if (err == nil) != accepted {
			t.Fatalf("reply %v: %v", reply, err)
		}
	}
	if err := (acknowledgedAgentUpdate{updateReply{err: errors.New("timeout")}}).Publish(t.Context(), "agent", nil, time.Second); err == nil {
		t.Fatal("unconfirmed update accepted")
	}
}

func TestAgentUpdateRetryPostgres(t *testing.T) {
	db := wolTestDB(t)
	if err := db.Exec(`CREATE TABLE logs_pendingaction(id bigserial PRIMARY KEY,agent_id bigint,entry_time timestamptz,action_type text,status text,details jsonb)`).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	details := []byte(`{"version":"2.11.1-qdt15"}`)
	id, due, err := pendingAgentUpdateDue(db, 21, now)
	if err != nil || !due || id != 0 {
		t.Fatal(id, due, err)
	}
	if claimed, err := claimAgentUpdate(db, 21, id, details, now); err != nil || !claimed {
		t.Fatal(claimed, err)
	}
	id, due, err = pendingAgentUpdateDue(db, 21, now.Add(29*time.Minute))
	if err != nil || due || id == 0 {
		t.Fatal("duplicate update allowed too soon", id, due, err)
	}
	sameID, due, err := pendingAgentUpdateDue(db, 21, now.Add(agentUpdateRetryDelay))
	if err != nil || !due || sameID != id {
		t.Fatal("stale update remains blocked", sameID, due, err)
	}
	if claimed, err := claimAgentUpdate(db, 21, id, details, now.Add(agentUpdateRetryDelay)); err != nil || !claimed {
		t.Fatal(claimed, err)
	}
	_, due, err = pendingAgentUpdateDue(db, 21, now.Add(31*time.Minute))
	if err != nil || due {
		t.Fatal("retry delay used original creation time", due, err)
	}
	var count int64
	db.Table("logs_pendingaction").Count(&count)
	if count != 1 {
		t.Fatal("retry created duplicate pending actions", count)
	}
	if err := db.Exec("UPDATE logs_pendingaction SET entry_time=?,details='{}'", now.Add(-time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	if _, due, err = pendingAgentUpdateDue(db, 21, now); err != nil || !due {
		t.Fatal("legacy pending action remains blocked", due, err)
	}
}

func TestAgentUpdateBatchContinuesAfterUnreachableAgentPostgres(t *testing.T) {
	db := wolTestDB(t)
	for _, query := range []string{
		`ALTER TABLE agents_agent ADD COLUMN version text DEFAULT '2.11.1-qdt10', ADD COLUMN goarch text DEFAULT 'amd64', ADD COLUMN plat text DEFAULT 'windows'`,
		`CREATE TABLE logs_pendingaction(id bigserial PRIMARY KEY,agent_id bigint,entry_time timestamptz,action_type text,status text,details jsonb)`,
		`INSERT INTO agents_agent(id,agent_id,hostname,site_id) VALUES(23,'batch-second','Second',11)`,
	} {
		if err := db.Exec(query).Error; err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{DB: db, LatestAgentVersion: "2.11.1-qdt15", AgentArtifactBaseURL: "https://example.test/2.11.1-qdt15"}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	calls := 0
	app.Post("/", func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{ID: 9, IsSuperuser: true}})
		return s.agentUpdateWithPublisher(c, func(context.Context, string, map[string]any, time.Duration) error {
			calls++
			if calls == 1 {
				return errors.New("unreachable")
			}
			return nil
		}, func(context.Context, string, string) (map[string]string, error) {
			return map[string]string{"tacticalagent-v2.11.1-qdt15-windows-amd64.exe": strings.Repeat("a", 64)}, nil
		})
	})
	req := httptest.NewRequest("POST", "/", strings.NewReader(`{"agent_ids":["agent-visible","batch-second"]}`))
	req.Header.Set("Content-Type", "application/json")
	res, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 || calls != 2 || !strings.Contains(string(body), `"queued":2`) || !strings.Contains(string(body), `"deferred":1`) {
		t.Fatalf("batch aborted: %d, %d, %s", res.StatusCode, calls, body)
	}
	var count int64
	if err := db.Table("logs_pendingaction").Count(&count).Error; err != nil || count != 2 {
		t.Fatal(fmt.Sprint("batch claims lost: ", count), err)
	}
}

type firstUpdateUnavailable struct{ calls int }

func (b *firstUpdateUnavailable) Publish(context.Context, string, map[string]any, time.Duration) error {
	b.calls++
	if b.calls == 1 {
		return errors.New("unreachable")
	}
	return nil
}

func TestAutomaticAgentUpdateRetriesStaleClaimsPostgres(t *testing.T) {
	db := scheduledJobsDB(t)
	now := time.Now().UTC()
	addJobAgent(t, db, 1, "linux", "amd64", "2.11.1-qdt6", now)
	addJobAgent(t, db, 2, "linux", "amd64", "2.11.1-qdt10", now)
	if err := db.Exec(`INSERT INTO logs_pendingaction(agent_id,entry_time,action_type,status,details)
 VALUES(1,?,'agentupdate','pending','{"version":"2.11.1-qdt10"}')`, now.Add(-time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	s := &Server{DB: db}
	manifest := func(context.Context, string, string) (map[string]string, error) {
		return map[string]string{"qdt-rmm-agent-linux-amd64": strings.Repeat("a", 64)}, nil
	}
	stats, err := s.autoUpdateAgents(t.Context(), nil, now, "2.11.1-qdt15", "https://example.test/2.11.1-qdt15", true, false, 0, manifest)
	if err != nil || stats.Due != 2 {
		t.Fatalf("retry preview: %+v %v", stats, err)
	}
	bus := &firstUpdateUnavailable{}
	stats, err = s.autoUpdateAgents(t.Context(), bus, now, "2.11.1-qdt15", "https://example.test/2.11.1-qdt15", false, false, 0, manifest)
	if err != nil || stats.Due != 2 || stats.Published != 1 || stats.Failed != 1 || bus.calls != 2 {
		t.Fatalf("retry batch stopped after failed delivery: %+v %v calls=%d", stats, err, bus.calls)
	}
	var count int64
	if err := db.Table("logs_pendingaction").Where("action_type='agentupdate' AND status='pending' AND details->>'version'='2.11.1-qdt15'").Count(&count).Error; err != nil || count != 2 {
		t.Fatal("retry lost or duplicated pending work", count, err)
	}
	stats, err = s.autoUpdateAgents(t.Context(), bus, now, "2.11.1-qdt15", "https://example.test/2.11.1-qdt15", false, false, 0, manifest)
	if err != nil || stats.Due != 0 || bus.calls != 2 {
		t.Fatalf("immediate automatic replay: %+v %v", stats, err)
	}
}
