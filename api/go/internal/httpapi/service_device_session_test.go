package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

func testServiceDevicePortal(t *testing.T, db *gorm.DB, personal, otherCustomer string) {
	t.Helper()
	exec := func(query string, args ...any) {
		t.Helper()
		if err := db.Exec(query, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	migration, err := os.ReadFile("../../migrations/070_service_device_sessions.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(migration))
	exec(string(migration))
	// Agent tokens are looked up by hash (migration 150, needs the 070 trigger function).
	tokenHashes, err := os.ReadFile("../../migrations/150_agent_token_hashes.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(tokenHashes))
	agentIDs := []int64{}
	for i := 1; i <= 2; i++ {
		var row struct{ ID int64 }
		err := db.Raw(`INSERT INTO agents_agent(agent_id,hostname,site_id,monitoring_type,description,mesh_node_id,goarch,plat,version,last_seen,overdue_email_alert,overdue_text_alert,overdue_dashboard_alert,offline_time,overdue_time,check_interval,needs_reboot,choco_installed,maintenance_mode,block_policy_inheritance,default_shell,default_shell_custom)
            VALUES(?,?,1,'workstation','','','amd64','windows','1.0.0',now(),false,false,false,4,30,120,false,false,false,false,'use_global','') RETURNING id`, fmt.Sprintf("help-device-%d", i), fmt.Sprintf("Help PC %d", i)).Scan(&row).Error
		if err != nil {
			t.Fatal(err)
		}
		agentIDs = append(agentIDs, row.ID)
		exec(`INSERT INTO accounts_user(id,password,is_superuser,username,first_name,last_name,email,is_staff,date_joined,is_active,block_dashboard_login,dark_mode,show_community_scripts,agent_dblclick_action,default_agent_tbl_tab,agents_per_page,client_tree_sort,client_tree_splitter,loading_bar_color,dash_info_color,dash_positive_color,dash_negative_color,dash_warning_color,clear_search_when_switching,is_installer_user,agent_id)
            VALUES(?,'!',false,?,'','','',false,now(),true,false,false,false,'','',50,'',30,'','','','','',false,false,?)`, 201600+i, fmt.Sprintf("help-device-user-%d", i), row.ID)
		exec("INSERT INTO authtoken_token(key,created,user_id) VALUES(?,now(),?)", strings.Repeat(fmt.Sprint(i), 40), 201600+i)
	}
	s := &Server{DB: db, ServiceDesk: ServiceDeskConfig{PortalURL: "https://portal.example.test"}, passwordExchange: &servicePasswordExchange{}}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerServicePortal(app)
	call := func(method, path, body, authorization, cookie string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, "https://api.example.test"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Portal-Request", "1")
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		}
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: portalCookie, Value: cookie})
		}
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != want {
			t.Fatalf("device portal %s %s: %d, want %d: %s", method, path, res.StatusCode, want, data)
		}
		if res.Header.Get("Cache-Control") != "no-store" {
			t.Fatal("device response is cacheable")
		}
		return data
	}
	base := "/service_desk/portal/"
	grant := func(key string) string {
		t.Helper()
		data := call("POST", "/api/v3/support/session/", `{"agent_id":999999,"client_id":2}`, "Token "+key, "", 200)
		var out struct {
			Token     string
			Scope     string
			ExpiresAt time.Time `json:"expires_at"`
		}
		if err := json.Unmarshal(data, &out); err != nil || !portalCredential(out.Token) || !portalCredential(out.Scope) || !out.ExpiresAt.After(time.Now()) || out.ExpiresAt.After(time.Now().Add(16*time.Minute)) {
			t.Fatalf("invalid grant: %v", err)
		}
		if strings.Contains(string(data), key) {
			t.Fatal("agent credential leaked into grant")
		}
		var saved serviceDeviceSession
		if err := db.Table("go_service_device_session").Where("digest=?", portalDigest(out.Token)).Take(&saved).Error; err != nil {
			t.Fatal(err)
		}
		if saved.AgentTokenDigest != portalDigest(key) || saved.SiteID != 1 || saved.ClientID != 1 {
			t.Fatalf("grant not bound to authenticated agent: %+v", saved)
		}
		return out.Token
	}
	tokenA, tokenB := grant(strings.Repeat("1", 40)), grant(strings.Repeat("2", 40))
	authA, authB := "Bearer "+tokenA, "Bearer "+tokenB
	call("POST", "/api/v3/support/session/", "", "", "", 401)
	call("POST", "/api/v3/support/session/", "", authA, "", 401)
	call("GET", base+"tickets/", "", "Token "+strings.Repeat("1", 40), "", 401)
	me := call("GET", base+"me/", "", authA, "", 200)
	if !strings.Contains(string(me), `"mode":"device"`) {
		t.Fatal("missing device identity")
	}
	created := call("POST", base+"tickets/", `{"title":"Device private ticket","body":"Device details","agent_id":999999,"site_id":3,"client_id":2}`, authA, "", 201)
	var ticket struct{ ID int64 }
	if err := json.Unmarshal(created, &ticket); err != nil {
		t.Fatal(err)
	}
	var saved serviceRecord
	if err := db.Table("go_service_record").Where("id=?", ticket.ID).Take(&saved).Error; err != nil {
		t.Fatal(err)
	}
	if saved.AgentID == nil || *saved.AgentID != agentIDs[0] || saved.SiteID != 1 || saved.RequesterID != nil || saved.PortalClientID == nil || *saved.PortalClientID != 1 {
		t.Fatalf("unsafe device ticket: %+v", saved)
	}
	path := base + fmt.Sprintf("tickets/%d/", ticket.ID)
	call("GET", path, "", authA, "", 200)
	call("GET", path, "", authB, "", 404)
	call("GET", path, "", "", personal, 200)
	call("GET", path, "", "", otherCustomer, 404)
	for _, key := range []string{authB} {
		list := call("GET", base+"tickets/", "", key, "", 200)
		if strings.Contains(string(list), "Device private ticket") {
			t.Fatal("other device's ticket leaked")
		}
		call("POST", path+"comments/", `{"body":"not allowed"}`, key, "", 404)
	}
	exec("INSERT INTO go_service_comment(record_id,body,author,public) VALUES(?,'private-device-sentinel','staff',false)", ticket.ID)
	if strings.Contains(string(call("GET", path, "", authA, "", 200)), "private-device-sentinel") {
		t.Fatal("internal note leaked")
	}
	call("POST", path+"comments/", `{"body":"Device response"}`, authA, "", 201)
	call("GET", path+"password-exchange/", "", authA, "", 403)
	var imageData bytes.Buffer
	if err := png.Encode(&imageData, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(map[string]any{"data": imageData.Bytes(), "request_id": "aaaaaaaa-5555-4555-8555-111111111111"})
	uploaded := call("POST", path+"screenshots/", string(payload), authA, "", 201)
	var file struct{ ID int64 }
	if err := json.Unmarshal(uploaded, &file); err != nil {
		t.Fatal(err)
	}
	download := fmt.Sprintf("%sscreenshots/%d/", path, file.ID)
	if !bytes.Equal(call("GET", download, "", authA, "", 200), imageData.Bytes()) {
		t.Fatal("device screenshot differs")
	}
	call("GET", download, "", authB, "", 404)
	call("GET", path+"screenshots/", "", authB, "", 404)
	// Device attachments: identity from the session only; query parameters cannot redirect them.
	attach := func(authorization, ticketPath string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest("POST", "https://api.example.test"+ticketPath+"attachments/?kind=diagnosis&name=geraetediagnose.json&agent_id=999999&site_id=3", strings.NewReader(`{"hostname":"Help PC 1"}`))
		req.Header.Set("X-Portal-Request", "1")
		req.Header.Set("Authorization", authorization)
		req.Header.Set("Idempotency-Key", "cccccccc-3333-4333-8333-000000000001")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("device attachment: %d want %d: %s", res.StatusCode, want, data)
		}
		return data
	}
	attach(authB, path, 404)
	var diagnosis struct{ ID int64 }
	json.Unmarshal(attach(authA, path, 201), &diagnosis)
	var stored struct {
		RecordID int64
		Actor    string
	}
	db.Table(portalScreenshotTable).Select("record_id,actor").Where("id=?", diagnosis.ID).Take(&stored)
	if stored.RecordID != ticket.ID || !strings.HasPrefix(stored.Actor, "Gerät Help PC 1") {
		t.Fatalf("device attachment stored wrongly: %+v", stored)
	}
	call("GET", path+"attachments/", "", authB, "", 404)
	if !strings.Contains(string(call("GET", path+"attachments/", "", "", personal, 200)), "geraetediagnose.json") {
		t.Fatal("company contact cannot see the device diagnosis")
	}
	call("GET", path+"attachments/", "", "", otherCustomer, 404)
	// A device cannot see a company-wide ticket without an explicit device link.
	personalCreated := call("POST", base+"tickets/", `{"title":"Personal portal only","body":"Personal"}`, "", personal, 201)
	var personalTicket struct{ ID int64 }
	json.Unmarshal(personalCreated, &personalTicket)
	call("GET", base+fmt.Sprintf("tickets/%d/", personalTicket.ID), "", authA, "", 404)
	call("POST", base+"logout/", "", authB, "", 204)
	call("GET", base+"me/", "", authB, personal, 401) // Never fall back to a valid personal cookie.
	// Reassignment revokes permanently, even if the old assignment is later restored.
	exec("UPDATE agents_agent SET site_id=3 WHERE id=?", agentIDs[0])
	call("GET", path, "", authA, "", 401)
	exec("UPDATE agents_agent SET site_id=1 WHERE id=?", agentIDs[0])
	call("GET", path, "", authA, "", 401)
	tokenA = grant(strings.Repeat("1", 40))
	authA = "Bearer " + tokenA
	exec("UPDATE clients_site SET client_id=2 WHERE id=1")
	call("GET", path, "", authA, "", 401)
	exec("UPDATE clients_site SET client_id=1 WHERE id=1")
	call("GET", path, "", authA, "", 401)
	tokenA = grant(strings.Repeat("1", 40))
	authA = "Bearer " + tokenA
	exec("UPDATE accounts_user SET is_active=false WHERE id=201601")
	call("GET", path, "", authA, "", 401)
	exec("UPDATE accounts_user SET is_active=true WHERE id=201601")
	call("GET", path, "", authA, "", 401)
	tokenA = grant(strings.Repeat("1", 40))
	authA = "Bearer " + tokenA
	exec("UPDATE authtoken_token SET key=? WHERE user_id=201601", strings.Repeat("3", 40))
	call("GET", path, "", authA, "", 401)
	call("POST", "/api/v3/support/session/", "", "Token "+strings.Repeat("1", 40), "", 401)
	tokenA = grant(strings.Repeat("3", 40))
	authA = "Bearer " + tokenA
	exec("UPDATE go_service_device_session SET expires_at=now()-interval '1 second' WHERE digest=?", portalDigest(tokenA))
	call("GET", path, "", authA, "", 401)
	call("GET", base+"me/", "", "", personal, 200)
}

// Eine Gerätesitzung mit dem alten Token der Schonfrist wäre sofort beendet (sie hängt am
// key_hash); die API lehnt sie deshalb klar ab, bevor sie etwas speichert.
func TestServiceDeviceSessionRefusesPreviousToken(t *testing.T) {
	s := &Server{}
	agent := int64(1)
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Post("/", func(c fiber.Ctx) error {
		c.Locals(agentCallbackPrincipalKey{}, &accounts.AgentTokenPrincipal{UserID: 10, AgentID: &agent, IsActive: true, Match: "previous"})
		return c.Next()
	}, s.issueServiceDeviceSession)
	req := httptest.NewRequest("POST", "/", nil)
	req.Header.Set("Authorization", "Token old-token")
	res, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != 409 || !strings.Contains(string(body), "neuen Token") {
		t.Fatalf("previous token: %d %s", res.StatusCode, body)
	}
}
