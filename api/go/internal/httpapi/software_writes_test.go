package httpapi

import (
	"encoding/json"
	"errors"
	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
)

func TestSoftwareInstallName(t *testing.T) {
	for _, raw := range []string{"", `null`, `false`, `12`, `[]`, `{}`, `""`, `" \t "`, `"--source=evil"`, `"packages.config"`, `"local.nupkg"`, `" A+ B "`, `"Ä-package"`, `"../package"`} {
		if _, err := softwareInstallName(json.RawMessage(raw)); err == nil {
			t.Fatalf("accepted invalid name %s", raw)
		}
	}
	for _, name := range []string{"firefox", "package.with-dashes", "7zip.install", "my_tool"} {
		raw, _ := json.Marshal(name)
		got, err := softwareInstallName(raw)
		if err != nil || got != name {
			t.Fatalf("changed or rejected valid name %q", name)
		}
	}
}

func TestSoftwareInstallAck(t *testing.T) {
	for _, tc := range []struct {
		reply             any
		err               error
		accepted, failure bool
	}{
		{"ok", nil, true, false}, {"timeout", nil, false, false},
		{"error", nil, false, false}, {nil, agentbus.ErrTimeout, false, false},
		{nil, agentbus.ErrUnavailable, false, false}, {nil, agentbus.ErrInvalidReply, false, true},
		{map[string]any{"success": true}, nil, false, true}, {nil, nil, false, true},
		{nil, errors.New("canceled"), false, true},
	} {
		accepted, err := softwareInstallAck(tc.reply, tc.err)
		if accepted != tc.accepted || (err != nil) != tc.failure {
			t.Fatalf("got %v %v for %#v/%v", accepted, err, tc.reply, tc.err)
		}
	}
}

func TestSoftwareInstallDefiniteRejection(t *testing.T) {
	if !softwareInstallRejected("denied", nil) || !softwareInstallRejected("", nil) {
		t.Fatal("explicit rejection must allow pending-only cleanup")
	}
	for _, reply := range []any{"ok", "timeout", "natsdown", nil, false, map[string]any{"error": "failed"}} {
		if softwareInstallRejected(reply, nil) {
			t.Fatalf("ambiguous reply permits deletion: %#v", reply)
		}
	}
	for _, err := range []error{agentbus.ErrTimeout, agentbus.ErrUnavailable, agentbus.ErrInvalidReply, errors.New("canceled")} {
		if softwareInstallRejected("denied", err) {
			t.Fatal("transport error permits deletion")
		}
	}
}

func TestSoftwareDurableClaimPostgres(t *testing.T) {
	db := scheduledJobsDB(t)
	addJobAgent(t, db, 1, "windows", "amd64", "2.11.0", time.Now())
	if err := db.Exec("UPDATE agents_agent SET agent_id=? WHERE id=1", "software-test-agent-000001").Error; err != nil {
		t.Fatal(err)
	}
	var id string
	if err := db.Table("agents_agent").Where("id=1").Pluck("agent_id", &id).Error; err != nil {
		t.Fatal(err)
	}
	s := &Server{DB: db, NATS: &agentbus.Client{URL: "nats://127.0.0.1:1"}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{Username: "software-operator", IsSuperuser: true}})
		return c.Next()
	})
	app.Post("/software/:agent_id/", require("can_manage_software"), s.writeAgentSoftware)
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest("POST", "/software/"+id+"/", strings.NewReader(`{"name":"7zip"}`))
		req.Header.Set("Content-Type", "application/json")
		res, err := app.Test(req, fiber.TestConfig{Timeout: 10 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if (i == 0 && res.StatusCode < 400) || (i == 1 && res.StatusCode != 409) {
			t.Fatalf("attempt %d status %d", i, res.StatusCode)
		}
	}
	var jobs, audits int64
	if err := db.Table("logs_pendingaction").Count(&jobs).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Table("logs_auditlog").Count(&audits).Error; err != nil {
		t.Fatal(err)
	}
	if jobs != 1 || audits != 1 {
		t.Fatalf("durable claims=%d audit=%d", jobs, audits)
	}
}
