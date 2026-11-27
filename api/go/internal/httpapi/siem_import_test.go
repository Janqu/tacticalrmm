package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func siemTestAlert(sequence int64) agentbus.SIEMEvent {
	return agentbus.SIEMEvent{
		Sequence: sequence, Time: time.Now().UTC(), Kind: "ids_finding", Source: "ids",
		DestinationIP: "192.0.2.16",
		Finding: &agentbus.SIEMFinding{
			Vector: "outbound_beacon", Severity: "medium", Direction: "outbound",
			DestinationIP: "::ffff:192.0.2.16", DestinationPort: 443, Process: "curl", Detail: "TLS beacon",
		},
	}
}

func TestSIEMPageValidation(t *testing.T) {
	agent := siemAgent{ID: 1, SiteID: 2, AgentID: "agent-a"}
	cursor := siemCursor{SiteID: agent.SiteID}
	batch := agentbus.SIEMBatch{
		AgentID: agent.AgentID, StreamID: "abc", DroppedThrough: 2, DroppedPending: 1, NextAfter: 4,
		Events: []agentbus.SIEMEvent{{Sequence: 3, Kind: "auth_success"}, siemTestAlert(4)},
	}
	next, alerts, err := normalizeSIEMPage(agent, cursor, batch)
	if err != nil || next.LostEvents != 3 || next.Sequence != 4 || len(alerts) != 1 ||
		alerts[0]["destination_ip"] != "192.0.2.16" || alerts[0]["site_id"] != agent.SiteID {
		t.Fatalf("invalid normalization: %+v %+v %v", next, alerts, err)
	}
	batch.NextAfter, batch.Events = 4, nil
	next, _, err = normalizeSIEMPage(agent, next, batch)
	if err != nil || next.LostEvents != 3 {
		t.Fatalf("replayed metadata counted again: %+v %v", next, err)
	}
	batch.AgentID = "wrong-agent"
	if _, _, err := normalizeSIEMPage(agent, next, batch); !errors.Is(err, agentbus.ErrInvalidReply) {
		t.Fatal("accepted a foreign reply")
	}
	batch.AgentID, batch.StreamID = agent.AgentID, "new"
	if _, _, err := normalizeSIEMPage(agent, next, batch); !errors.Is(err, agentbus.ErrInvalidReply) {
		t.Fatal("accepted an unannounced stream reset")
	}
	batch.Reset, batch.NextAfter, batch.Events = true, 3, []agentbus.SIEMEvent{siemTestAlert(3)}
	reset, _, err := normalizeSIEMPage(agent, next, batch)
	if err != nil || reset.LostEvents != 6 || reset.Resets != 1 || reset.StreamID != "new" {
		t.Fatalf("stream reset not persisted: %+v %v", reset, err)
	}
	batch.Events[0].Sequence = 4
	if _, _, err := normalizeSIEMPage(agent, next, batch); !errors.Is(err, agentbus.ErrInvalidReply) {
		t.Fatal("accepted a bogus event sequence")
	}
}

func TestSIEMSiteTransferDrainsUnreadAlerts(t *testing.T) {
	agent := siemAgent{ID: 1, SiteID: 2, AgentID: "agent-a"}
	cursor := siemCursor{SiteID: 1, StreamID: "abc", Sequence: 6, LostEvents: 12, DroppedPending: 2, PendingWatermark: 2}
	batch := agentbus.SIEMBatch{
		AgentID: "agent-a", StreamID: "abc", DroppedThrough: 7, DroppedPending: 3,
		NextAfter: 8, More: true, Events: []agentbus.SIEMEvent{siemTestAlert(8)},
	}
	next, alerts, err := normalizeSIEMPage(agent, cursor, batch)
	if err != nil || !next.RebasePending || next.SiteID != 2 || next.LostEvents != 0 || len(alerts) != 0 {
		t.Fatalf("old tenant backlog was not discarded: %+v %+v %v", next, alerts, err)
	}
	batch.More = false
	batch.NextAfter, batch.Events = 9, []agentbus.SIEMEvent{siemTestAlert(9)}
	next, alerts, err = normalizeSIEMPage(agent, next, batch)
	if err != nil || next.RebasePending || len(alerts) != 0 {
		t.Fatalf("did not catch up safely: %+v %+v %v", next, alerts, err)
	}
	batch.NextAfter, batch.Events = 10, []agentbus.SIEMEvent{siemTestAlert(10)}
	next, alerts, err = normalizeSIEMPage(agent, next, batch)
	if err != nil || next.LostEvents != 0 || len(alerts) != 1 {
		t.Fatalf("did not resume under new tenant: %+v %+v %v", next, alerts, err)
	}
}

func TestSIEMIngestAndScopePostgres(t *testing.T) {
	dsn := os.Getenv("TRMM_SIEM_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set TRMM_SIEM_TEST_POSTGRES to an isolated loopback database")
	}
	endpoint, err := url.Parse(dsn)
	if err != nil || endpoint.Hostname() != "127.0.0.1" || endpoint.Path != "/qdt_siem_test" || endpoint.Port() == "" {
		t.Fatal("an isolated loopback qdt_siem_test database is required")
	}
	db, err := gorm.Open(postgres.Open(dsn))
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	sqlDB.SetMaxOpenConns(1)
	schema := "siem_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	exec := func(query string, args ...any) {
		t.Helper()
		if err := db.Exec(query, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE SCHEMA " + schema)
	t.Cleanup(func() { _ = db.Exec("DROP SCHEMA " + schema + " CASCADE").Error })
	exec("SET search_path=" + schema)
	exec(`CREATE TABLE clients_client (id integer PRIMARY KEY, name text);
 CREATE TABLE clients_site (id integer PRIMARY KEY, client_id integer, name text);
 CREATE TABLE agents_agent (id integer PRIMARY KEY, agent_id text, site_id integer, hostname text, last_seen timestamptz);
 CREATE TABLE accounts_user (id integer PRIMARY KEY, agent_id integer, username text, is_active boolean, is_superuser boolean,
 is_staff boolean, is_installer_user boolean);
 CREATE TABLE authtoken_token (user_id integer, key text);
 CREATE TABLE accounts_role_can_view_sites (role_id integer, site_id integer);
 CREATE TABLE accounts_role_can_view_clients (role_id integer, client_id integer);
 INSERT INTO clients_client VALUES (1,'A'),(2,'B');
 INSERT INTO clients_site VALUES (1,1,'A site'),(2,2,'B site');
 INSERT INTO agents_agent VALUES (1,'agent-a',1,'device-a',now()),(2,'agent-b',2,'device-b',now());
 INSERT INTO accounts_user VALUES (1,1,'agent-a',true,false,false,false),(2,2,'agent-b',true,false,false,false);
 INSERT INTO authtoken_token VALUES (1,'test'),(2,'test');
 INSERT INTO accounts_role_can_view_sites VALUES (1,1),(2,2);`)
	for _, file := range []string{"080_siem.sql", "081_siem_site_mutes.sql"} {
		migration, err := os.ReadFile("../../migrations/" + file)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(migration))
	}
	now := time.Now().UTC()
	token := uuid.NewString()
	exec("INSERT INTO go_siem_cursor(agent_id,site_id,next_poll_at,poll_token) VALUES(1,1,?,?),(2,2,?,?)", now.Add(time.Minute), token, now.Add(time.Minute), token)
	s := &Server{DB: db}
	ack := func(agent siemAgent, through int64) {
		t.Helper()
		batch := agentbus.SIEMBatch{
			AgentID: agent.AgentID, StreamID: "stream", DroppedThrough: through,
			NextAfter: through + 1, Events: []agentbus.SIEMEvent{siemTestAlert(through + 1)},
		}
		next, alerts, err := normalizeSIEMPage(agent, siemCursor{SiteID: agent.SiteID}, batch)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.commitSIEMPage(context.Background(), agent, token, next, alerts, now); err != nil {
			t.Fatal(err)
		}
		// A retry after an ambiguous response must preserve exactly one alert.
		if err := s.commitSIEMPage(context.Background(), agent, token, next, alerts, now); err != nil {
			t.Fatal(err)
		}
	}
	ack(siemAgent{ID: 1, SiteID: 1, AgentID: "agent-a"}, 1)
	ack(siemAgent{ID: 2, SiteID: 2, AgentID: "agent-b"}, 2)
	role := &accounts.Role{ID: 1, CanListAlerts: true}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Use(func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{Role: role})
		return c.Next()
	})
	app.Get("/alerts/siem/", s.readSIEMAlerts)
	app.Get("/alerts/siem/:pk/", s.readSIEMAlerts)
	request := func(path string, status int) []byte {
		t.Helper()
		response, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil))
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		raw, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != status {
			t.Fatalf("%s: response %d: %s (%v)", path, response.StatusCode, raw, err)
		}
		return raw
	}
	var page siemAlertPage
	body := request("/alerts/siem/?severity=medium", 200)
	if err := json.Unmarshal(body, &page); err != nil || len(page.Events) != 1 || len(page.Gaps) != 1 ||
		page.Events[0].AgentID != "agent-a" || page.Gaps[0].AgentID != "agent-a" || page.Gaps[0].LostEvents != 1 {
		t.Fatalf("bad scoped page: %s (%v)", body, err)
	}
	request("/alerts/siem/1/", 200)
	request("/alerts/siem/3/", 404)
	request("/alerts/siem/?limit=0", 400)
	exec("INSERT INTO go_siem_site_mute(site_id,vector,destination_ip,destination_port) VALUES(1,'outbound_beacon','192.0.2.16',443)")
	body = request("/alerts/siem/", 200)
	if err := json.Unmarshal(body, &page); err != nil || len(page.Events) != 0 {
		t.Fatalf("site-muted alert was not hidden: %s (%v)", body, err)
	}
	body = request("/alerts/siem/?include_muted=true", 200)
	if err := json.Unmarshal(body, &page); err != nil || len(page.Events) != 1 || page.Events[0].MuteID == 0 {
		t.Fatalf("site-muted alert was not marked: %s (%v)", body, err)
	}
	role.ID = 2
	request("/alerts/siem/3/", 200)
	exec("UPDATE agents_agent SET site_id=2 WHERE id=1")
	request("/alerts/siem/1/", 404)
	body = request("/alerts/siem/?agent_id=agent-a", 200)
	if err := json.Unmarshal(body, &page); err != nil || len(page.Events) != 0 || len(page.Gaps) != 0 {
		t.Fatalf("old tenant data visible after transfer: %s (%v)", body, err)
	}
	role.CanListAlerts = false
	request("/alerts/siem/", 403)
}
