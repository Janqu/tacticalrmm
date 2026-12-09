package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestSecurityAnalyticsDatabase(t *testing.T) {
	dsn := os.Getenv("QDT_SIEM_AI_TEST_DATABASE")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string) {
		t.Helper()
		if err := db.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TABLE clients_site(id int primary key,client_id int); CREATE TABLE agents_agent(id int primary key,site_id int,agent_id text); CREATE TABLE go_siem_site_mute(site_id int,vector text,destination_ip text,destination_port int);")
	migration, err := os.ReadFile("../../migrations/080_siem.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(migration))
	exec("INSERT INTO clients_site VALUES(1,1),(2,2); INSERT INTO agents_agent VALUES(1,1,'example-security-agent-01'); INSERT INTO go_siem_site_mute VALUES(1,'mute','',0)")
	exec(`INSERT INTO go_siem_alert (agent_id,site_id,stream_id,sequence,time,source,kind,vector,severity,stage,direction,source_ip,source_port,destination_ip,destination_port,protocol,process,detail,event_id)
 SELECT 1,CASE n WHEN 5 THEN 2 ELSE 1 END,'x',n,now() - CASE n WHEN 3 THEN interval '2 days' ELSE interval '1 minute' END,'ids','ids_finding',CASE n WHEN 4 THEN 'mute' ELSE 'example' END,CASE n WHEN 2 THEN 'low' ELSE 'high' END,'','','',0,'',0,'log',CASE n WHEN 2 THEN '' ELSE 'example.exe' END,'',0 FROM generate_series(1,5)n`)
	s := Server{DB: db}
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{IsSuperuser: true}})
		return c.Next()
	})
	app.Get("/agents/:agent_id/security-analytics/", s.securityAnalytics)
	for _, tc := range []struct {
		period       string
		slots, total int
	}{{"24h", 24, 2}, {"7d", 7, 3}} {
		r, e := app.Test(httptest.NewRequest("GET", "/agents/example-security-agent-01/security-analytics/?period="+tc.period, nil))
		if e != nil {
			t.Fatal(e)
		}
		var row struct {
			Buckets   []securityBucket
			Processes []securityProcess
		}
		if r.StatusCode != 200 {
			t.Fatal(r.StatusCode)
		}
		e = json.NewDecoder(r.Body).Decode(&row)
		r.Body.Close()
		if e != nil {
			t.Fatal(e)
		}
		high, unknown := int64(0), int64(0)
		for _, b := range row.Buckets {
			high += b.High
			unknown += b.Unassigned
		}
		if len(row.Buckets) != tc.slots || unknown != 1 || high != int64(tc.total-1) || len(row.Processes) != 1 || row.Processes[0].Total != high || row.Processes[0].AlertID != 1 {
			t.Fatal(row)
		}
	}
}
