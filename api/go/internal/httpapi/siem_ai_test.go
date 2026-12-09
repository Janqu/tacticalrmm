package httpapi

import (
	"encoding/json"
	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"io"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestSIEMAIExcludesRawEvidence(t *testing.T) {
	r := siemReview{Vector: "ssh_root_login", Severity: "high", Hostname: "private-host", SourceIP: "192.168.3.15", DestinationIP: "8.8.8.8", Detail: "private-raw-log"}
	data, _ := json.Marshal(siemAIMessages(r, 3))
	for _, private := range []string{r.Hostname, r.SourceIP, r.DestinationIP, r.Detail} {
		if strings.Contains(string(data), private) {
			t.Fatal("raw telemetry in AI context")
		}
	}
	for _, want := range []string{"ssh_root_login", "privat", "öffentlich", "gleiche_regel_auf_geraet_in_30_min"} {
		if !strings.Contains(string(data), want) {
			t.Fatal(want)
		}
	}
}

func TestSIEMAITicketRecommendation(t *testing.T) {
	for _, tc := range []struct {
		raw              string
		valid, recommend bool
	}{
		{`{"assessment":"Prüfen","ticket_recommended":true}`, true, true},
		{`<think>metadata</think>{"assessment":"Prüfen","ticket_recommended":true}`, true, true},
		{`<think>{"assessment":"unvollständig","ticket_recommended":true}`, false, false},
		{`{"assessment":"Beobachten","ticket_recommended":false}`, true, false},
		{`{"assessment":"Nur Text"}`, false, false},
		{`{"assessment":" ","ticket_recommended":true}`, false, false},
		{`{"assessment":"x","ticket_recommended":"yes"}`, false, false},
	} {
		_, rec, ok := parseSIEMAssessment(tc.raw)
		if ok != tc.valid || rec != tc.recommend {
			t.Fatal(tc.raw, ok, rec)
		}
	}
}

func TestSIEMAITicketDatabase(t *testing.T) {
	dsn := os.Getenv("QDT_SIEM_AI_TEST_DATABASE")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	tx := db.Begin()
	defer tx.Rollback()
	exec := func(sql string) {
		t.Helper()
		if err := tx.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE SCHEMA qdt_ai_test")
	exec("SET LOCAL search_path TO qdt_ai_test")
	exec("CREATE TABLE clients_client(id int primary key,name text); CREATE TABLE clients_site(id int primary key,client_id int,name text); CREATE TABLE agents_agent(id int primary key,agent_id text,site_id int,hostname text); CREATE TABLE go_service_record(id bigserial primary key,site_id int,agent_id int,kind text,title text,body text,body_text text,status text,priority text,ticket_type text,category text,version int,author text,portal_client_id int,portal_visible boolean,created_at timestamptz,updated_at timestamptz,merged_into_id bigint,team text,assignee_id int); CREATE TABLE go_service_assignment_rule(id int,position int,enabled bool)")
	for _, name := range []string{"080_siem.sql", "112_siem_ai_ticket.sql"} {
		data, err := os.ReadFile("../../migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(data))
	}
	if err := tx.AutoMigrate(&audit.Entry{}); err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO clients_client VALUES (1,'test'); INSERT INTO clients_site VALUES(2,1,'test'); INSERT INTO agents_agent VALUES(3,'agent',2,'device')")
	exec("INSERT INTO go_siem_alert(agent_id,site_id,stream_id,sequence,time,source,kind,vector,severity,stage,direction,source_ip,source_port,destination_ip,destination_port,protocol,process,detail,event_id,ai_assessment) SELECT 3,2,'abc',n,now(),'ids','ids_finding','ssh_root_login','high','','','',0,'',0,'log','','test',0,'Analyse' FROM generate_series(1,2) n")
	s := Server{DB: tx}
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{IsSuperuser: true, Username: "test"}})
		return c.Next()
	})
	app.Post("/alerts/siem/:pk/ai/:action/", s.siemAI)
	for _, id := range []string{"1", "1", "2"} {
		resp, err := app.Test(httptest.NewRequest("POST", "/alerts/siem/"+id+"/ai/ticket/", nil))
		if err != nil {
			t.Fatal(err)
		}
		var row struct {
			TicketID int64 `json:"ticket_id"`
		}
		if resp.StatusCode != 200 {
			data, _ := io.ReadAll(resp.Body)
			t.Fatalf("%d: %s", resp.StatusCode, data)
		}
		err = json.NewDecoder(resp.Body).Decode(&row)
		resp.Body.Close()
		if err != nil || row.TicketID != 1 {
			t.Fatal(row, err)
		}
	}
	var count int64
	if err := tx.Table("go_service_record").Where("site_id=2 AND agent_id=3 AND NOT portal_visible").Count(&count).Error; err != nil || count != 1 {
		t.Fatal(count, err)
	}
	exec("UPDATE agents_agent SET site_id=4 WHERE id=3")
	resp, err := app.Test(httptest.NewRequest("POST", "/alerts/siem/1/ai/ticket/", nil))
	if err != nil || resp.StatusCode != 404 {
		t.Fatal(resp, err)
	}
	resp.Body.Close()
}

func TestSIEMAIRegisteredRoutes(t *testing.T) {
	s := Server{}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerSIEMReads(app)
	for _, tc := range []struct{ method, path string }{
		{"GET", "/alerts/siem/1/ai/"}, {"POST", "/alerts/siem/1/ai/analyze/"}, {"POST", "/alerts/siem/1/ai/ticket/"},
	} {
		r, e := app.Test(httptest.NewRequest(tc.method, tc.path, nil))
		if e != nil {
			t.Fatal(e)
		}
		r.Body.Close()
		if r.StatusCode != 401 && r.StatusCode != 403 {
			t.Fatalf("%s: %d", tc.path, r.StatusCode)
		}
	}
}

func TestSIEMHetznerOverride(t *testing.T) {
	t.Setenv("QDT_SIEM_AI_PROVIDER", "hetzner")
	core := map[string]any{"ai_provider": "minimax", "minimax_model": "m", "minimax_token": "other"}
	if _, err := siemAIProvider(core); err == nil {
		t.Fatal("missing Hetzner credentials must stop analysis")
	}
	core["hetzner_model"] = "model"
	core["hetzner_token"] = "test"
	p, err := siemAIProvider(core)
	if err != nil || p.id != "hetzner" || p.token != "test" || core["ai_provider"] != "minimax" {
		t.Fatal("wrong SIEM provider")
	}
}
