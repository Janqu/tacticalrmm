package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// The list trims wmi_detail in SQL; the table columns must still come out.
func TestAgentListWMIProjectionPostgres(t *testing.T) {
	if os.Getenv("TRMM_STATUS_TEST_POSTGRES") != "1" {
		t.Skip("set TRMM_STATUS_TEST_POSTGRES=1 for disposable local PostgreSQL")
	}
	db, err := gorm.Open(postgres.Open("postgresql://postgres:trmm-test-only@127.0.0.1:55439/trmm_go_test"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := db.DB()
	defer conn.Close()
	tx := db.Begin()
	defer tx.Rollback()
	schema := fmt.Sprintf("agent_list_test_%d", time.Now().UnixNano())
	sql, err := os.ReadFile("../../migrations/000_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	tags, err := os.ReadFile("../../migrations/118_agent_tags.sql")
	if err != nil {
		t.Fatal(err)
	}
	wmi := `{"cpu":[[{"Name":"Intel Core i7"}]],"bios":[[{"SerialNumber":"SN-42"}]],"comp_sys":[[{"Manufacturer":"LENOVO","Model":"T14"}]],` +
		`"comp_sys_prod":[[{"Version":"ThinkPad T14"}]],"network_config":[[{"IPAddress":["10.0.0.5"]}]],"usb":[[{"Name":"dropped"}]]}`
	for _, q := range []string{
		"CREATE SCHEMA " + schema,
		strings.ReplaceAll(string(sql), "public.", schema+"."),
		"SET LOCAL search_path TO " + schema,
		string(tags),
		`INSERT INTO clients_client(id,name,block_policy_inheritance,failing_checks) VALUES(1,'C',false,'{}')`,
		`INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks) VALUES(1,'S',1,false,'{}')`,
	} {
		if err := tx.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	// Fill NOT NULL columns with type defaults.
	var cols []struct{ TableName, ColumnName, DataType string }
	tx.Raw("SELECT table_name, column_name, data_type FROM information_schema.columns WHERE table_schema=current_schema() AND table_name IN ('agents_agent','core_coresettings') AND is_nullable='NO' AND column_default IS NULL AND column_name<>'id'").Scan(&cols)
	for _, c := range cols {
		def := map[string]string{"boolean": "false", "integer": "0", "bigint": "0", "smallint": "0", "ARRAY": "'{}'", "jsonb": "'{}'", "timestamp with time zone": "now()"}[c.DataType]
		if def == "" {
			def = "''"
		}
		if err := tx.Exec("ALTER TABLE " + c.TableName + ` ALTER COLUMN "` + c.ColumnName + `" SET DEFAULT ` + def).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`INSERT INTO core_coresettings DEFAULT VALUES`,
		`INSERT INTO agents_agent (id, agent_id, hostname, site_id, plat, monitoring_type, wmi_detail) VALUES (1,'a1','pc1',1,'windows','workstation','` + wmi + `')`,
		`INSERT INTO agents_agent (id, agent_id, hostname, site_id, plat, monitoring_type, wmi_detail) VALUES (2,'a2','pc2',1,'windows','workstation','[]')`,
	} {
		if err := tx.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{DB: tx, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Get("/agents/", func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{Username: "admin", IsSuperuser: true}})
		return c.Next()
	}, s.agentList)
	res, err := app.Test(httptest.NewRequest("GET", "/agents/", nil))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	var rows []map[string]any
	if res.StatusCode != 200 || json.Unmarshal(body, &rows) != nil || len(rows) != 2 {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
	// Same table columns as from the untrimmed inventory.
	full := agentTableEntry(&agentListRow{Plat: "windows", WMIDetail: json.RawMessage(wmi)}, nil, time.Now())
	for _, key := range []string{"cpu_model", "graphics", "local_ips", "make_model", "physical_disks", "serial_number"} {
		want, _ := json.Marshal(full[key])
		got, _ := json.Marshal(rows[0][key])
		if string(got) != string(want) {
			t.Fatalf("%s: got %s want %s", key, got, want)
		}
	}
	if rows[0]["serial_number"] != "SN-42" {
		t.Fatal(rows[0]["serial_number"])
	}
}
