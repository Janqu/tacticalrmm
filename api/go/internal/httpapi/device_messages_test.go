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

func TestDeviceMessageInputLimits(t *testing.T) {
	valid := func() deviceMessageInput {
		return deviceMessageInput{Title: " Neustart heute ", Body: "Bitte um 17 Uhr\r\nneu starten.\tDanke", ExpiresHours: 24}
	}
	in := valid()
	if err := in.normalize(); err != nil || in.Title != "Neustart heute" || in.Body != "Bitte um 17 Uhr\nneu starten.\tDanke" || in.Level != "info" {
		t.Fatalf("valid input rejected or not normalized: %v %+v", err, in)
	}
	for name, change := range map[string]func(*deviceMessageInput){
		"empty title":    func(m *deviceMessageInput) { m.Title = "  " },
		"long title":     func(m *deviceMessageInput) { m.Title = strings.Repeat("ä", deviceMessageTitleMax+1) },
		"title newline":  func(m *deviceMessageInput) { m.Title = "a\nb" },
		"empty body":     func(m *deviceMessageInput) { m.Body = "\n" },
		"long body":      func(m *deviceMessageInput) { m.Body = strings.Repeat("x", deviceMessageBodyMax+1) },
		"body control":   func(m *deviceMessageInput) { m.Body = "a\x00b" },
		"body escape":    func(m *deviceMessageInput) { m.Body = "a\x1b[2Jb" },
		"invalid utf8":   func(m *deviceMessageInput) { m.Body = "a\xffb" },
		"unknown level":  func(m *deviceMessageInput) { m.Level = "critical" },
		"negative hours": func(m *deviceMessageInput) { m.ExpiresHours = -1 },
		"too long valid": func(m *deviceMessageInput) { m.ExpiresHours = deviceMessageHoursMax + 1 },
	} {
		in := valid()
		change(&in)
		if in.normalize() == nil {
			t.Errorf("%s accepted", name)
		}
	}
	in = valid()
	in.Body = strings.Repeat("ü", deviceMessageBodyMax)
	in.Level = "wichtig"
	if err := in.normalize(); err != nil {
		t.Fatalf("limit counts bytes instead of characters: %v", err)
	}
}

func TestDeviceMessageStaffPermissions(t *testing.T) {
	agent := int64(5)
	cases := []struct {
		name       string
		p          accounts.Principal
		list, send bool
	}{
		{"superuser", accounts.Principal{User: accounts.User{IsSuperuser: true}}, true, true},
		{"superuser role", accounts.Principal{Role: &accounts.Role{IsSuperuser: true}}, true, true},
		{"messenger", accounts.Principal{Role: &accounts.Role{CanListAgents: true, CanSendDeviceMessages: true}}, true, true},
		{"technician without message right", accounts.Principal{Role: &accounts.Role{CanListAgents: true, CanRunScripts: true}}, true, false},
		{"viewer", accounts.Principal{Role: &accounts.Role{CanListAgents: true}}, true, false},
		{"message right without agent list", accounts.Principal{Role: &accounts.Role{CanSendDeviceMessages: true}}, false, false},
		{"no role", accounts.Principal{}, false, false},
		{"agent account", accounts.Principal{User: accounts.User{IsSuperuser: true, AgentID: &agent}}, false, false},
		{"installer", accounts.Principal{User: accounts.User{IsSuperuser: true, IsInstallerUser: true}}, false, false},
	}
	for _, tc := range cases {
		app := fiber.New()
		app.Use(func(c fiber.Ctx) error { p := tc.p; c.Locals("principal", &p); return c.Next() })
		ok := func(c fiber.Ctx) error { return c.SendStatus(204) }
		app.Get("/", deviceMessageListPermission, ok)
		app.Post("/", deviceMessageSendPermission, ok)
		for method, want := range map[string]bool{"GET": tc.list, "POST": tc.send} {
			res, err := app.Test(httptest.NewRequest(method, "/", nil))
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if (res.StatusCode == 204) != want {
				t.Errorf("%s %s: %d", tc.name, method, res.StatusCode)
			}
		}
	}
}

func TestDeviceMessageRoutesRequireAuthentication(t *testing.T) {
	s := &Server{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), ServiceDesk: ServiceDeskConfig{PortalURL: "https://portal.example.test"}}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerServiceDesk(app)
	agent := "/service_desk/agents/" + strings.Repeat("a", 30) + "/messages/"
	for _, route := range [][2]string{{"GET", agent}, {"POST", agent}} {
		req := httptest.NewRequest(route[0], route[1], nil)
		req.Header.Set("X-Portal-Request", "1")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Fatalf("%v: %d", route, res.StatusCode)
		}
	}
}

// TestDeviceMessagesPostgres needs a disposable database (TRMM_SERVICE_DESK_TEST_DSN); all
// changes run in one rolled-back transaction inside a throwaway schema.
func TestDeviceMessagesPostgres(t *testing.T) {
	dsn := os.Getenv("TRMM_SERVICE_DESK_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := db.DB()
	defer conn.Close()
	tx := db.Begin()
	defer tx.Rollback()
	exec := func(sql string, args ...any) {
		t.Helper()
		if err := tx.Exec(sql, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	schema := fmt.Sprintf("device_message_test_%d", time.Now().UnixNano())
	initial, err := os.ReadFile("../../migrations/000_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(strings.NewReplacer("public.", schema+".", "SCHEMA IF NOT EXISTS public", "SCHEMA IF NOT EXISTS "+schema, "search_path TO public", "search_path TO "+schema).Replace(string(initial)))
	exec("SET LOCAL search_path TO " + schema)
	for _, name := range []string{"070_service_device_sessions.sql", "150_agent_token_hashes.sql", "106_device_messages.sql", "106_device_messages.sql", "109_device_message_permission.sql", "109_device_message_permission.sql"} {
		migration, err := os.ReadFile("../../migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(migration))
	}
	exec(`INSERT INTO clients_client(id,name,block_policy_inheritance,failing_checks) VALUES(1,'Kunde',false,'{}'),(2,'Andere',false,'{}')`)
	exec(`INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks) VALUES(1,'Büro',1,false,'{}'),(2,'Lager',1,false,'{}'),(3,'Fremd',2,false,'{}')`)
	agentIDs := map[string]string{}
	pks := map[string]int64{}
	sessions := map[string]string{}
	for i, site := range []int{1, 2, 3} {
		name := fmt.Sprintf("pc%d", i+1)
		agentIDs[name] = fmt.Sprintf("device-message-agent-%02d-xxxxxxxx", i+1)
		var row struct{ ID int64 }
		err := tx.Raw(`INSERT INTO agents_agent(agent_id,hostname,site_id,monitoring_type,description,mesh_node_id,goarch,plat,version,last_seen,overdue_email_alert,overdue_text_alert,overdue_dashboard_alert,offline_time,overdue_time,check_interval,needs_reboot,choco_installed,maintenance_mode,block_policy_inheritance,default_shell,default_shell_custom)
			VALUES(?,?,?,'workstation','','','amd64','windows','1.0.0',now(),false,false,false,4,30,120,false,false,false,false,'use_global','') RETURNING id`, agentIDs[name], strings.ToUpper(name), site).Scan(&row).Error
		if err != nil {
			t.Fatal(err)
		}
		pks[name] = row.ID
		userID := 301700 + i
		key := strings.Repeat(fmt.Sprint(i+1), 40)
		exec(`INSERT INTO accounts_user(id,password,is_superuser,username,first_name,last_name,email,is_staff,date_joined,is_active,block_dashboard_login,dark_mode,show_community_scripts,agent_dblclick_action,default_agent_tbl_tab,agents_per_page,client_tree_sort,client_tree_splitter,loading_bar_color,dash_info_color,dash_positive_color,dash_negative_color,dash_warning_color,clear_search_when_switching,is_installer_user,agent_id)
			VALUES(?,'!',false,?,'','','',false,now(),true,false,false,false,'','',50,'',30,'','','','','',false,false,?)`, userID, name+"-agent", row.ID)
		exec("INSERT INTO authtoken_token(key,created,user_id) VALUES(?,now(),?)", key, userID)
		raw := strings.Repeat(fmt.Sprintf("%x", i+10), 64)
		client := 1
		if site == 3 {
			client = 2
		}
		exec(`INSERT INTO go_service_device_session(digest,agent_id,user_id,site_id,client_id,agent_token_digest,expires_at) VALUES(?,?,?,?,?,?,now()+interval '10 minutes')`,
			portalDigest(raw), row.ID, userID, site, client, portalDigest(key))
		sessions[name] = "Bearer " + raw
	}
	role := func(name string, send bool, site int) *accounts.Role {
		// Scripts alone no longer allow sending: only can_send_device_messages does.
		r := accounts.Role{Name: name, CanListAgents: true, CanRunScripts: !send, CanSendDeviceMessages: send}
		if err := tx.Omit("CanViewMDM", "CanManageMDM", "CanManageUSB", "CanRemoteInput", "CanRemoteClipboard", "CanManageTickets", "CanViewCustomerPrivateNotes", "CanViewDeviceCredentials").Create(&r).Error; err != nil {
			t.Fatal(err)
		}
		exec("INSERT INTO accounts_role_can_view_sites(role_id,site_id) VALUES(?,?)", r.ID, site)
		return &r
	}
	actors := map[string]*accounts.Principal{
		"tech":     {User: accounts.User{ID: 1, Username: "tech"}, Role: role("Technik", true, 1)},
		"viewer":   {User: accounts.User{ID: 2, Username: "viewer"}, Role: role("Ansicht", false, 1)},
		"outsider": {User: accounts.User{ID: 3, Username: "outsider"}, Role: role("Fremd", true, 3)},
		"admin":    {User: accounts.User{ID: 4, Username: "admin", IsSuperuser: true}},
	}
	s := &Server{DB: tx, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), ServiceDesk: ServiceDeskConfig{PortalURL: "https://portal.example.test"}, passwordExchange: &servicePasswordExchange{}}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	staff := "/staff/agents/:agent_id/messages/"
	inject := func(c fiber.Ctx) error { c.Locals("principal", actors[c.Get("X-Actor")]); return c.Next() }
	app.Get(staff, inject, deviceMessageListPermission, s.deviceMessageList)
	app.Post(staff, inject, deviceMessageSendPermission, deviceMessageSendRate(), s.deviceMessageSend)
	s.registerServicePortal(app)
	s.registerDeviceMessages(app)
	call := func(method, path, body, actor, auth string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Portal-Request", "1")
		if actor != "" {
			req.Header.Set("X-Actor", actor)
		}
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s (%s): %d, want %d: %s", method, path, actor, res.StatusCode, want, data)
		}
		return data
	}
	sends := map[string]int{}
	send := func(actor, agent, body string, want int) deviceMessage {
		t.Helper()
		sends[actor]++
		var m deviceMessage
		data := call("POST", "/staff/agents/"+agentIDs[agent]+"/messages/", body, actor, "", want)
		if want == 201 {
			if err := json.Unmarshal(data, &m); err != nil {
				t.Fatal(err)
			}
		}
		return m
	}
	html := `<img src=x onerror=alert(1)>`
	first := send("tech", "pc1", `{"title":"Wartung `+html+`","body":"Heute 17 Uhr\nNeustart","level":"wichtig","expires_hours":2}`, 201)
	if first.CreatedBy != "tech" || first.Level != "wichtig" || first.ExpiresAt == nil || first.Title != "Wartung "+html {
		t.Fatalf("unexpected message: %+v", first)
	}
	send("viewer", "pc1", `{"title":"x","body":"y"}`, 403)   // can_run_scripts without can_send_device_messages
	send("tech", "pc2", `{"title":"x","body":"y"}`, 403)     // site not visible to the role
	send("outsider", "pc1", `{"title":"x","body":"y"}`, 403) // other customer
	send("tech", "pc1", `{"title":"x","body":"","level":"info"}`, 400)
	call("POST", "/staff/agents/"+strings.Repeat("z", 30)+"/messages/", `{"title":"x","body":"y"}`, "admin", "", 404)
	other := send("admin", "pc2", `{"title":"Nur Lager","body":"Lager-PC"}`, 201)
	foreign := send("admin", "pc3", `{"title":"Fremdkunde","body":"geheim"}`, 201)

	var entry struct {
		Action, Message string
		DebugInfo       string
	}
	if err := tx.Table("logs_auditlog").Select("action,message,debug_info::text AS debug_info").Where("action='device_message' AND username='tech'").Take(&entry).Error; err != nil {
		t.Fatal(err)
	}
	if strings.Contains(entry.Message+entry.DebugInfo, "Neustart") || !strings.Contains(entry.DebugInfo, fmt.Sprint(first.ID)) {
		t.Fatalf("audit entry leaks text or misses the message: %+v", entry)
	}

	// Staff lists: viewers may read, other customers may not.
	listed := string(call("GET", "/staff/agents/"+agentIDs["pc1"]+"/messages/", "", "viewer", "", 200))
	if !strings.Contains(listed, "Wartung") || !strings.Contains(listed, `"can_send":false`) {
		t.Fatalf("viewer list: %s", listed)
	}
	if !strings.Contains(string(call("GET", "/staff/agents/"+agentIDs["pc1"]+"/messages/", "", "tech", "", 200)), `"can_send":true`) {
		t.Fatal("technician not offered sending")
	}
	call("GET", "/staff/agents/"+agentIDs["pc1"]+"/messages/", "", "outsider", "", 403)

	// Devices see only their own messages.
	inbox := func(device string) []deviceMessage {
		t.Helper()
		var out struct{ Results []deviceMessage }
		if err := json.Unmarshal(call("GET", "/service_desk/portal/device/messages/", "", "", sessions[device], 200), &out); err != nil {
			t.Fatal(err)
		}
		return out.Results
	}
	if got := inbox("pc1"); len(got) != 1 || got[0].ID != first.ID || got[0].Body != "Heute 17 Uhr\nNeustart" {
		t.Fatalf("pc1 inbox: %+v", got)
	}
	if got := inbox("pc2"); len(got) != 1 || got[0].ID != other.ID {
		t.Fatalf("pc2 inbox: %+v", got)
	}
	device := "/service_desk/portal/device/messages/"
	for _, id := range []int64{other.ID, foreign.ID} {
		call("POST", fmt.Sprintf("%s%d/read/", device, id), "", "", sessions["pc1"], 404)
		call("POST", fmt.Sprintf("%s%d/ack/", device, id), `{"windows_user":"x"}`, "", sessions["pc1"], 404)
	}
	call("GET", device, "", "", "", 401)
	call("GET", device, "", "", "Bearer "+strings.Repeat("0", 64), 401)
	call("GET", device, "", "", "Token "+strings.Repeat("1", 40), 401) // agent credential is not a device session

	// Read, then acknowledge; the first acknowledgement is kept.
	path := fmt.Sprintf("%s%d/", device, first.ID)
	call("POST", path+"read/", "", "", sessions["pc1"], 204)
	call("POST", path+"ack/", `{"windows_user":"`+strings.Repeat("u", 257)+`"}`, "", sessions["pc1"], 400)
	call("POST", path+"ack/", `{"windows_user":"BÜRO\\anna"}`, "", sessions["pc1"], 204)
	call("POST", path+"ack/", `{"windows_user":"BÜRO\\ben"}`, "", sessions["pc1"], 204)
	if len(inbox("pc1")) != 0 {
		t.Fatal("acknowledged message still delivered")
	}
	var saved deviceMessage
	if err := tx.Where("id=?", first.ID).Take(&saved).Error; err != nil {
		t.Fatal(err)
	}
	if saved.ReadAt == nil || saved.AckedAt == nil || saved.AckedBy == nil || *saved.AckedBy != `BÜRO\anna` {
		t.Fatalf("read/ack state: %+v", saved)
	}
	var unchanged deviceMessage
	if err := tx.Where("id=?", other.ID).Take(&unchanged).Error; err != nil || unchanged.ReadAt != nil || unchanged.AckedAt != nil {
		t.Fatalf("another device's message changed: %+v %v", unchanged, err)
	}

	// Expired messages and messages from before a site move are not delivered.
	exec("UPDATE go_device_message SET created_at=now()-interval '2 hours', expires_at=now()-interval '1 minute' WHERE id=?", other.ID)
	if len(inbox("pc2")) != 0 {
		t.Fatal("expired message delivered")
	}
	exec("UPDATE go_device_message SET site_id=2 WHERE id=?", foreign.ID)
	if len(inbox("pc3")) != 0 {
		t.Fatal("message from another site delivered")
	}

	// At most deviceMessageOpenMax unacknowledged messages wait on one device.
	exec(`INSERT INTO go_device_message(agent_id,site_id,created_by,title,body) SELECT ?,1,'seed','t','b' FROM generate_series(1,?)`, pks["pc1"], deviceMessageOpenMax)
	send("tech", "pc1", `{"title":"x","body":"y"}`, 409)
	if got := inbox("pc1"); len(got) != deviceMessageOpenMax {
		t.Fatalf("inbox not capped: %d", len(got))
	}
	// The per-user send rate is 20 per minute, failed attempts included.
	for sends["tech"] < 20 {
		send("tech", "pc2", `{"title":"x","body":"y"}`, 403)
	}
	send("tech", "pc1", `{"title":"x","body":"y"}`, 429)
	send("admin", "pc2", `{"title":"Andere Person","body":"eigener Zähler"}`, 201)
}
