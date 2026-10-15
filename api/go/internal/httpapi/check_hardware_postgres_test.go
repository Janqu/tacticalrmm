package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// Invoked from the existing callback test so authentication, tenant ownership,
// alert tables and enrollment use the same schema as ordinary checks.
func hardwareCallbackIntegration(t *testing.T, tx *gorm.DB, agentPK int64, agentID, token string) {
	t.Helper()
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := tx.Exec(sql, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"004_matrix_delivery_queue.sql"} {
		raw, err := os.ReadFile("../../migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		exec(strings.ReplaceAll(strings.ReplaceAll(string(raw), "BEGIN;", ""), "COMMIT;", ""))
	}
	bodies := []string{}
	var mu sync.Mutex
	mock := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer hardware-test-token" {
			t.Error("missing Matrix authentication")
			w.WriteHeader(401)
			return
		}
		if r.Method == "GET" {
			w.WriteHeader(404)
			fmt.Fprint(w, `{"errcode":"M_NOT_FOUND"}`)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		var payload struct {
			Body string `json:"body"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		bodies = append(bodies, payload.Body)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"event_id":"$hardware-test"}`)
	}))
	defer mock.Close()
	exec(`INSERT INTO alerts_matrixchannel(id,name,homeserver,room_id,token_key,enabled,severities,send_resolved) VALUES(801,'Hardware test',?,'!hardware:test','hardware-test',true,'["warning","error"]',true)`, mock.URL)
	exec(`INSERT INTO core_globalkvstore(name,value) VALUES('hardware-test','hardware-test-token')`)
	exec(`INSERT INTO agents_agent_matrix_channels(agent_id,matrixchannel_id) VALUES(?,801)`, agentPK)
	exec(`INSERT INTO checks_check(id,agent_id,check_type,run_interval,overridden_by_policy,email_alert,text_alert,dashboard_alert,fails_b4_alert,pass_if_svc_not_exist,event_id_is_wildcard,managed_by_policy,alert_severity,hardware_config)
 VALUES(801,?,'hardware',300,false,false,false,true,2,false,false,false,'warning','{"kind":"smart","recovery_samples":2}')`, agentPK)
	s := &Server{DB: tx, MatrixDeliveriesEnabled: true}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerCheckResults(app)
	at := time.Now().UTC().Add(-time.Minute)
	post := func(state string, want int) {
		t.Helper()
		at = at.Add(time.Second)
		sample := hardwareSample{Kind: "smart", CollectedAt: at, Readings: []hardwareReading{{Name: "NVMe 0", State: state, Detail: "test evidence"}}}
		body, _ := json.Marshal(map[string]any{"id": 801, "agent_id": agentID, "hardware": sample})
		req := httptest.NewRequest("PATCH", "/api/v3/checkrunner/", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Token "+token)
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("callback: %d %s", res.StatusCode, data)
		}
	}
	count := func(want int64) {
		t.Helper()
		var n int64
		if err := tx.Table("alerts_matrixdelivery").Where("channel_id=801").Count(&n).Error; err != nil || n != want {
			t.Fatalf("deliveries %d want %d: %v", n, want, err)
		}
	}
	deliver := func() {
		t.Helper()
		if err := s.deliverOneMatrix(t.Context(), mock.Client()); err != nil {
			t.Fatal(err)
		}
	}
	post("warning", 200)
	count(0)
	post("warning", 200)
	count(1)
	deliver()
	post("warning", 200)
	count(1)
	post("error", 200)
	count(2)
	deliver()
	post("unknown", 200)
	count(2)
	post("ok", 200)
	count(2)
	post("ok", 200)
	count(3)
	deliver()
	mu.Lock()
	messages := append([]string(nil), bodies...)
	mu.Unlock()
	if len(messages) != 3 || !strings.Contains(messages[0], "NVMe 0") || !strings.Contains(messages[1], "error") || !strings.Contains(messages[2], "Entwarnung") {
		t.Fatalf("Matrix messages: %q", messages)
	}
	exec("UPDATE agents_agent SET maintenance_mode=true WHERE id=?", agentPK)
	post("error", 200)
	post("error", 200)
	count(3)
	exec("UPDATE agents_agent SET maintenance_mode=false WHERE id=?", agentPK)
}
