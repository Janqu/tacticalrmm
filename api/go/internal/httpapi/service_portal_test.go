package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/quotedprintable"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/servicemail"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

type serviceTestTransport func(*http.Request) (*http.Response, error)

func (f serviceTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func serviceTestResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

// serviceTestMIME decodes a Graph MIME upload (Notify): Auto-Submitted, and
// the header block followed by the decoded text; other bodies pass through.
func serviceTestMIME(body string) (bool, string) {
	raw, err := base64.StdEncoding.DecodeString(body)
	if err != nil {
		return false, body
	}
	parsed, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return false, body
	}
	text, _ := io.ReadAll(quotedprintable.NewReader(parsed.Body))
	head, _, _ := strings.Cut(string(raw), "\r\n\r\n")
	return parsed.Header.Get("Auto-Submitted") == "auto-generated", head + "\r\n\r\n" + string(text)
}

func testServicePortalPostgres(t *testing.T, db *gorm.DB) {
	t.Helper()
	exec := func(query string, args ...any) {
		t.Helper()
		if err := db.Exec(query, args...).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO clients_client(id,name,block_policy_inheritance,failing_checks) VALUES(2,'Other firm',false,'{}')`)
	exec(`INSERT INTO clients_site(id,name,client_id,block_policy_inheritance,failing_checks) VALUES(3,'Other firm site',2,false,'{}')`)
	contacts := []serviceContact{{Email: "alice@example.test", Name: "Alice", SiteID: 1, ClientID: 1, Enabled: true}, {Email: "bob@example.test", SiteID: 2, ClientID: 1, Enabled: true}, {Email: "other@example.test", SiteID: 3, ClientID: 2, Enabled: true}}
	for i := range contacts {
		if err := db.Table("go_service_contact").Create(&contacts[i]).Error; err != nil {
			t.Fatal(err)
		}
	}
	alice, bob, other := contacts[0], contacts[1], contacts[2]
	s := &Server{DB: db, ServiceDesk: ServiceDeskConfig{PortalURL: "https://portal.example.test"}, passwordExchange: &servicePasswordExchange{}}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerServicePortal(app)
	call := func(method, path, body, cookie string, header bool, want int) ([]byte, *http.Response) {
		t.Helper()
		req := httptest.NewRequest(method, "https://api.example.test/service_desk/portal/"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if header {
			req.Header.Set("X-Portal-Request", "1")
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
			t.Fatalf("%s %s: %d want %d: %s", method, path, res.StatusCode, want, data)
		}
		return data, res
	}
	session := func(contact serviceContact, purpose string) (string, portalToken) {
		t.Helper()
		raw, token, err := newPortalToken(contact.ID, purpose, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Table("go_service_portal_token").Create(&token).Error; err != nil {
			t.Fatal(err)
		}
		return raw, token
	}
	call("GET", "tickets/", "", "", true, 401)
	call("POST", "exchange/", `{"token":"bad"}`, "", false, 403)
	call("POST", "exchange/", `{"token":"bad"}`, "", true, 401)
	login, _ := session(alice, "login")
	_, res := call("POST", "exchange/", fmt.Sprintf(`{"token":%q}`, login), "", true, 200)
	var aliceSession string
	for _, cookie := range res.Cookies() {
		if cookie.Name == portalCookie {
			aliceSession = cookie.Value
			if !cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/" {
				t.Fatal("insecure portal cookie")
			}
		}
	}
	if aliceSession == "" {
		t.Fatal("missing session")
	}
	call("POST", "exchange/", fmt.Sprintf(`{"token":%q}`, login), "", true, 401)
	bobSession, _ := session(bob, "session")
	otherSession, _ := session(other, "session")
	exec(`INSERT INTO go_service_record(kind,site_id,title,body,body_text,category,author,status,priority,portal_visible,portal_client_ids,article_software_name)
		VALUES ('articles',1,'Internal guide','private','private','Guides','tester','open','normal',false,'[1]',''),
		       ('articles',1,'Client guide','visible','visible','Guides','tester','open','normal',true,'[1]',''),
		       ('articles',1,'Software guide','software','software','Guides','tester','open','normal',true,'[1]','Acme App'),
		       ('articles',1,'Other client guide','other','other','Guides','tester','open','normal',true,'[2]','')`)
	articles, _ := call("GET", "articles/", "", aliceSession, true, 200)
	if !strings.Contains(string(articles), "Client guide") || strings.Contains(string(articles), "Internal guide") || strings.Contains(string(articles), "Software guide") || strings.Contains(string(articles), "Other client guide") {
		t.Fatalf("article visibility before inventory: %s", articles)
	}
	var privateArticle, softwareArticle int64
	if err := db.Table("go_service_record").Where("title='Internal guide'").Select("id").Scan(&privateArticle).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Table("go_service_record").Where("title='Software guide'").Select("id").Scan(&softwareArticle).Error; err != nil {
		t.Fatal(err)
	}
	call("GET", fmt.Sprintf("articles/%d/", privateArticle), "", aliceSession, true, 404)
	call("GET", fmt.Sprintf("articles/%d/", softwareArticle), "", aliceSession, true, 404)
	call("GET", "articles/", "", otherSession, true, 200)
	exec(`INSERT INTO agents_agent(version,plat,hostname,agent_id,monitoring_type,overdue_email_alert,overdue_text_alert,overdue_dashboard_alert,offline_time,overdue_time,check_interval,needs_reboot,choco_installed,maintenance_mode,block_policy_inheritance,site_id,default_shell,default_shell_custom)
		VALUES ('1','linux','test-agent','article-inventory-agent','server',false,false,false,0,0,60,false,false,false,false,1,'','')`)
	exec(`INSERT INTO software_installedsoftware(agent_id,software) SELECT id,'[{"name":"Acme App","version":"1"}]'::jsonb FROM agents_agent WHERE agent_id='article-inventory-agent'`)
	articles, _ = call("GET", "articles/?search=Software", "", bobSession, true, 200)
	if !strings.Contains(string(articles), "Software guide") {
		t.Fatalf("software-scoped article missing: %s", articles)
	}
	call("GET", fmt.Sprintf("articles/%d/", softwareArticle), "", bobSession, true, 200)
	created, _ := call("POST", "tickets/", `{"title":"Portal request","body":"Company-visible body","site_id":3,"agent_id":123,"status":"closed"}`, aliceSession, true, 201)
	var id struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(created, &id); err != nil || id.ID == 0 {
		t.Fatalf("create %s", created)
	}
	path := fmt.Sprintf("tickets/%d/", id.ID)
	var saved serviceRecord
	if err := db.Table("go_service_record").Where("id=?", id.ID).Take(&saved).Error; err != nil {
		t.Fatal(err)
	}
	if saved.SiteID != 1 || saved.Status != "open" || saved.AgentID != nil || saved.RequesterID == nil || *saved.RequesterID != alice.ID || !saved.PortalVisible {
		t.Fatalf("unsafe portal create: %+v", saved)
	}
	callbackBody := `{"phone":"+49 6171 555555","body":"Kassenausfall","priority":"low","site_id":3}`
	call("POST", "tickets/callback/", callbackBody, "", true, 401)
	call("POST", "tickets/callback/", callbackBody, aliceSession, false, 403)
	call("POST", "tickets/callback/", `{"phone":"1......","body":"Test"}`, aliceSession, true, 400)
	callback, _ := call("POST", "tickets/callback/", callbackBody, aliceSession, true, 201)
	var callbackID struct{ ID int64 }
	if err := json.Unmarshal(callback, &callbackID); err != nil || callbackID.ID == 0 {
		t.Fatalf("callback create: %s", callback)
	}
	var callbackRecord serviceRecord
	if err := db.Table("go_service_record").Where("id=?", callbackID.ID).Take(&callbackRecord).Error; err != nil {
		t.Fatal(err)
	}
	if callbackRecord.SiteID != alice.SiteID || callbackRecord.Priority != "urgent" || callbackRecord.Category != "Rückruf" ||
		!strings.Contains(callbackRecord.Body, "+49 6171 555555") {
		t.Fatalf("unexpected callback: %+v", callbackRecord)
	}
	call("GET", fmt.Sprintf("tickets/%d/", callbackID.ID), "", otherSession, true, 404)
	call("GET", path, "", bobSession, true, 200)
	call("GET", path, "", otherSession, true, 404)
	call("POST", path+"comments/", `{"body":"cross-company"}`, otherSession, true, 404)
	call("GET", "tickets/?page=bad", "", aliceSession, true, 400)
	list, _ := call("GET", "tickets/", "", otherSession, true, 200)
	if strings.Contains(string(list), "Portal request") {
		t.Fatal("cross-company list leak")
	}
	exec("INSERT INTO go_service_comment(record_id,body,author,public) VALUES(?,?,?,false),(?,?,?,true)", id.ID, "private sentinel", "staff", id.ID, "public reply", "staff")
	exec("UPDATE go_service_comment SET minutes=45 WHERE record_id=? AND public", id.ID)
	detail, _ := call("GET", path, "", aliceSession, true, 200)
	for _, secret := range []string{"private sentinel", "requester_id", "agent_id", "site_id", "portal_client_id", "assignee_id", "assignee_name", "template_public", "team", "tags", "due_at", "minutes", "total_minutes"} {
		if strings.Contains(string(detail), secret) {
			t.Fatalf("portal leaked %s: %s", secret, detail)
		}
	}
	if !strings.Contains(string(detail), "public reply") {
		t.Fatal("public response hidden")
	}
	const assigneeID = 9147
	exec(`INSERT INTO accounts_user(id,password,is_superuser,username,first_name,last_name,email,is_staff,date_joined,is_active,block_dashboard_login,dark_mode,show_community_scripts,agent_dblclick_action,default_agent_tbl_tab,agents_per_page,client_tree_sort,client_tree_splitter,loading_bar_color,dash_info_color,dash_positive_color,dash_negative_color,dash_warning_color,clear_search_when_switching,is_installer_user)
		VALUES(?,'!',false,'handoff-assignee','','','',false,now(),true,false,false,false,'','',50,'',30,'','','','','',false,false)`, assigneeID)
	exec("UPDATE go_service_record SET assignee_id=? WHERE id=?", assigneeID, id.ID)
	handoffPath := path + "password-exchange/"
	key := servicePasswordKey{ticket: id.ID, requester: alice.ID, assignee: assigneeID, site: 1, client: 1}
	if err := s.passwordExchange.put(key, []byte("test-only-password")); err != nil {
		t.Fatal(err)
	}
	call("POST", handoffPath+"reveal/", "", aliceSession, false, 403)
	call("POST", handoffPath+"reveal/", "", bobSession, true, 403)
	call("POST", handoffPath+"reveal/", "", otherSession, true, 404)
	data, headers := call("GET", handoffPath, "", aliceSession, true, 200)
	if headers.Header.Get("Cache-Control") != "no-store" || strings.Contains(string(data), "test-only-password") {
		t.Fatal("handoff status leaked the password or was cacheable")
	}
	data, headers = call("POST", handoffPath+"reveal/", "", aliceSession, true, 200)
	if headers.Header.Get("Cache-Control") != "no-store" || string(data) != `{"password":"test-only-password"}` {
		t.Fatal("authorized one-time reveal failed")
	}
	call("POST", handoffPath+"reveal/", "", aliceSession, true, 404)
	call("POST", handoffPath+"send/", `{"password":"test-only-reverse"}`, aliceSession, true, 204)
	key.fromPortal = true
	if password, ok := s.passwordExchange.take(key); !ok || password != "test-only-reverse" {
		t.Fatal("portal handoff was not addressed to the ticket assignee")
	}
	exec("UPDATE go_service_record SET status='closed' WHERE id=?", id.ID)
	call("POST", path+"comments/", `{"body":"Company colleague response","public":false}`, bobSession, true, 201)
	if err := db.Table("go_service_record").Where("id=?", id.ID).Take(&saved).Error; err != nil {
		t.Fatal(err)
	}
	if saved.Status != "open" || saved.Version != 2 {
		t.Fatal("reply did not reopen/version ticket")
	}
	call("POST", path+"comments/", `{"body":" "}`, aliceSession, true, 400)
	testPortalListFilters(t, db, call, aliceSession, otherSession)
	testPortalScreenshotAccess(t, db, call, aliceSession, otherSession)
	testPortalAttachmentAccess(t, db, s, call, aliceSession, otherSession)
	testTicketPlusPostgres(t, db, s, call, aliceSession, otherSession)
	testServiceDevicePortal(t, db, aliceSession, otherSession)
	staff := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	staff.Use(func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{Username: "staff", IsSuperuser: true}})
		return c.Next()
	})
	staff.Post("/staff/:kind/:pk/comments/", s.serviceAddComment)
	staff.Put("/staff/:kind/:pk/", s.serviceSave)
	staffCall := func(method, path, body string, want int) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res, err := staff.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("staff %s: %d: %s", path, res.StatusCode, data)
		}
	}
	staffPath := fmt.Sprintf("/staff/tickets/%d/", id.ID)
	saved.ExpectedVersion = saved.Version
	saved.RequesterID = &other.ID
	badRequester, _ := json.Marshal(saved)
	staffCall("PUT", staffPath, string(badRequester), 400)
	staffCall("POST", staffPath+"comments/", `{"body":"Staff private note"}`, 201)
	staffCall("POST", staffPath+"comments/", `{"body":"Staff public reply","public":true}`, 201)
	var queued int64
	if err := db.Table("go_service_outbound").Where("record_id=?", id.ID).Count(&queued).Error; err != nil || queued != 1 {
		t.Fatal("private/public replies not isolated in mail queue")
	}
	if err := db.Exec("UPDATE go_service_outbound SET state='cancelled' WHERE record_id=?", id.ID).Error; err != nil {
		t.Fatal(err)
	}
	exec("UPDATE go_service_record SET portal_visible=false WHERE id=?", id.ID)
	call("GET", path, "", aliceSession, true, 404)
	exec("UPDATE go_service_record SET portal_visible=true WHERE id=?", id.ID)
	exec("UPDATE go_service_contact SET enabled=false WHERE id=?", alice.ID)
	call("GET", path, "", aliceSession, true, 401)
	exec("UPDATE go_service_contact SET enabled=true WHERE id=?", alice.ID)
	call("POST", "logout/", "", bobSession, true, 204)
	call("GET", "me/", "", bobSession, true, 401)
	movedSession, _ := session(bob, "session")
	exec("UPDATE clients_site SET client_id=2 WHERE id=2")
	call("GET", "me/", "", movedSession, true, 401)
	exec("UPDATE clients_site SET client_id=1 WHERE id=2")
	// Moving a site must not publish its previous firm's tickets to the new firm.
	exec("UPDATE clients_site SET client_id=2 WHERE id=1")
	call("GET", path, "", otherSession, true, 404)
	call("GET", "me/", "", aliceSession, true, 401)
	exec("UPDATE clients_site SET client_id=1 WHERE id=1")
	// A portal cookie never authenticates the internal RMM API.
	internal := NewServiceDesk(db, nil, nil, s.ServiceDesk)
	req := httptest.NewRequest("GET", "/service_desk/tickets/", nil)
	req.AddCookie(&http.Cookie{Name: portalCookie, Value: aliceSession})
	r, err := internal.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != 401 {
		t.Fatal("portal session admitted to staff API")
	}
	testServiceMailPostgres(t, db, s, alice, other, id.ID)
	mailSent := make(chan string, 2)
	s.ServiceDesk.Graph.Client = &http.Client{Transport: serviceTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "login.microsoftonline.com" {
			return serviceTestResponse(200, `{"access_token":"test-token","expires_in":3600}`), nil
		}
		data, _ := io.ReadAll(req.Body)
		mailSent <- string(data)
		return serviceTestResponse(202, ""), nil
	})}
	known, _ := call("POST", "login/", `{"email":"alice@example.test"}`, "", true, 202)
	unknown, _ := call("POST", "login/", `{"email":"nobody@example.test"}`, "", true, 202)
	if string(known) != string(unknown) {
		t.Fatal("login disclosed registered addresses")
	}
	select {
	case message := <-mailSent:
		auto, text := serviceTestMIME(message)
		if !auto {
			t.Fatal("login mail not marked auto-generated")
		}
		if !strings.Contains(text, "https://portal.example.test/#login=") {
			t.Fatal("login mail missing fragment credential")
		}
	case <-time.After(time.Second):
		t.Fatal("login email not sent")
	}
	call("POST", "login/", `{"email":"alice@example.test"}`, "", true, 202)
	var logins int64
	if err := db.Table("go_service_portal_token").Where("contact_id=? AND purpose='login'", alice.ID).Count(&logins).Error; err != nil || logins != 1 {
		t.Fatalf("login resend not bounded: %d %v", logins, err)
	}
	// Locking and deletion make login credentials single-use, including expired links.
	expired, token := session(alice, "login")
	exec("UPDATE go_service_portal_token SET expires_at=? WHERE digest=?", time.Now().Add(-time.Hour), token.Digest)
	call("POST", "exchange/", fmt.Sprintf(`{"token":%q}`, expired), "", true, 401)
}

func testServiceMailPostgres(t *testing.T, db *gorm.DB, s *Server, alice, other serviceContact, ticketID int64) {
	t.Helper()
	mailbox := "support@example.test"
	now := time.Now().UTC()
	sends := 0
	var autoSends []bool
	g := &servicemail.Graph{Config: servicemail.Config{TenantID: "tenant", ClientID: "client", ClientSecret: "test-secret", Mailbox: mailbox}}
	page := map[string]any{"value": []any{
		map[string]any{"id": "message-1", "conversationId": "conversation-1", "subject": "New email", "from": map[string]any{"emailAddress": map[string]string{"address": alice.Email}}, "receivedDateTime": now, "body": map[string]string{"contentType": "text", "content": "Message body"}},
		map[string]any{"id": "unknown", "subject": "Unknown sender", "from": map[string]any{"emailAddress": map[string]string{"address": "unknown@example.test"}}, "receivedDateTime": now, "body": map[string]string{"contentType": "text", "content": "Keep for review"}},
		map[string]any{"id": "cross-company", "subject": serviceMailSubject(ticketID, "Forged reference"), "from": map[string]any{"emailAddress": map[string]string{"address": other.Email}}, "receivedDateTime": now, "body": map[string]string{"contentType": "text", "content": "Other firm request"}},
		map[string]any{"id": "old-message", "subject": "Historical", "from": map[string]any{"emailAddress": map[string]string{"address": alice.Email}}, "receivedDateTime": now.Add(-time.Hour), "body": map[string]string{"contentType": "text", "content": "Do not import history"}},
		map[string]any{"id": "auto-reply", "subject": "Out of office", "from": map[string]any{"emailAddress": map[string]string{"address": alice.Email}}, "receivedDateTime": now, "body": map[string]string{"contentType": "text", "content": "Automatic reply"}, "internetMessageHeaders": []map[string]string{{"name": "Auto-Submitted", "value": "auto-replied"}}},
	}, "@odata.deltaLink": "https://graph.microsoft.com/v1.0/users/support@example.test/mailFolders/inbox/messages/delta?$deltatoken=next"}
	encoded, _ := json.Marshal(page)
	g.Client = &http.Client{Transport: serviceTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "login.microsoftonline.com" {
			return serviceTestResponse(200, `{"access_token":"test-token","expires_in":3600}`), nil
		}
		if strings.HasSuffix(req.URL.Path, "/sendMail") {
			sends++
			body, _ := io.ReadAll(req.Body)
			auto, _ := serviceTestMIME(string(body))
			autoSends = append(autoSends, auto)
			return serviceTestResponse(202, ""), nil
		}
		return serviceTestResponse(200, string(encoded)), nil
	})}
	s.ServiceDesk.Graph = g
	if err := db.Exec("INSERT INTO go_service_mailbox(mailbox,started_at) VALUES(?,?)", mailbox, now.Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := s.syncServiceMail(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := s.importServiceMail(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	var count int64
	if err := db.Table("go_service_inbound").Count(&count).Error; err != nil || count != 4 {
		t.Fatalf("dedup/history failed: %d %v", count, err)
	}
	var unknown serviceInbound
	if err := db.Table("go_service_inbound").Where("message_id='unknown'").Take(&unknown).Error; err != nil || unknown.State != "pending" || unknown.RecordID != nil {
		t.Fatal("unknown sender was silently routed")
	}
	var cross serviceInbound
	if err := db.Table("go_service_inbound").Where("message_id='cross-company'").Take(&cross).Error; err != nil || cross.RecordID == nil || *cross.RecordID == ticketID {
		t.Fatal("email reference crossed company boundary")
	}
	var first serviceInbound
	if err := db.Table("go_service_inbound").Where("message_id='message-1'").Take(&first).Error; err != nil || first.RecordID == nil {
		t.Fatal("email not imported")
	}
	first.ID = 0
	first.MessageID = "message-2"
	first.Subject = "RE: New email"
	first.State = "pending"
	first.RecordID = nil
	first.Body = "Thread reply"
	if err := db.Table("go_service_inbound").Create(&first).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.importServiceMail(context.Background()); err != nil {
		t.Fatal(err)
	}
	var threaded serviceInbound
	if err := db.Table("go_service_inbound").Where("message_id='message-2'").Take(&threaded).Error; err != nil || threaded.RecordID == nil {
		t.Fatal(err)
	}
	var comments int64
	if err := db.Table("go_service_comment").Where("record_id=? AND body='Thread reply' AND public", *threaded.RecordID).Count(&comments).Error; err != nil || comments != 1 {
		t.Fatal("reply threading failed")
	}
	for i := 0; i < 3; i++ {
		if _, err := s.deliverServiceMail(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if sends != 2 {
		t.Fatalf("new email acknowledgements: %d", sends)
	}
	sends = 0
	if err := db.Exec("INSERT INTO go_service_outbound(record_id,recipient_id,body) VALUES(?,?,?)", ticketID, alice.ID, "Public staff reply").Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := s.deliverServiceMail(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if sends != 1 {
		t.Fatalf("duplicate delivery: %d", sends)
	}
	// Acknowledgements are generated; a technician's public reply is not.
	if len(autoSends) != 3 || !autoSends[0] || !autoSends[1] || autoSends[2] {
		t.Fatalf("Auto-Submitted marking: %v", autoSends)
	}
	if err := db.Exec("INSERT INTO go_service_outbound(record_id,recipient_id,body) VALUES(?,?,?)", ticketID, alice.ID, "Revoked visibility").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("UPDATE go_service_record SET portal_visible=false WHERE id=?", ticketID).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.deliverServiceMail(context.Background()); err != nil {
		t.Fatal(err)
	}
	if sends != 1 {
		t.Fatal("revoked ticket sent to customer")
	}
	if err := db.Table("go_service_contact").Create(&serviceContact{Email: "unknown@example.test", SiteID: 1, ClientID: 1, Enabled: true}).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.importServiceMail(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := db.Table("go_service_inbound").Where("message_id='unknown'").Take(&unknown).Error; err != nil || unknown.State != "imported" || unknown.RecordID == nil {
		t.Fatal("explicit sender mapping did not release pending mail")
	}
	// Failed or uncertain deliveries require review, so another worker pass cannot duplicate them.
	if err := db.Exec("UPDATE go_service_outbound SET state='cancelled' WHERE state='pending'").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("UPDATE go_service_record SET portal_visible=true WHERE id=?", ticketID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO go_service_outbound(record_id,recipient_id,body) VALUES(?,?,?)", ticketID, alice.ID, "Delivery failure").Error; err != nil {
		t.Fatal(err)
	}
	g.Client = &http.Client{Transport: serviceTestTransport(func(req *http.Request) (*http.Response, error) {
		sends++
		return serviceTestResponse(503, "provider-secret"), nil
	})}
	for i := 0; i < 2; i++ {
		if _, err := s.deliverServiceMail(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if sends != 2 {
		t.Fatal("failed delivery replayed automatically")
	}
	var checkpoint serviceMailbox
	if err := db.Table("go_service_mailbox").Where("mailbox=?", mailbox).Take(&checkpoint).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.syncServiceMail(context.Background()); err == nil {
		t.Fatal("sync accepted failed provider response")
	}
	var after serviceMailbox
	if err := db.Table("go_service_mailbox").Where("mailbox=?", mailbox).Take(&after).Error; err != nil || after.Cursor != checkpoint.Cursor {
		t.Fatal("failed sync lost checkpoint")
	}
	// Each additional inbox owns its cursor and deduplication namespace.
	additional := &servicemail.Graph{Config: servicemail.Config{TenantID: "tenant", ClientID: "client", ClientSecret: "test-secret", Mailbox: "tech@example.test"}}
	additional.Client = &http.Client{Transport: serviceTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "login.microsoftonline.com" {
			return serviceTestResponse(200, `{"access_token":"test-token","expires_in":3600}`), nil
		}
		if req.Method != "GET" || !strings.Contains(req.URL.Path, "tech@example.test/mailFolders/inbox/messages/delta") {
			t.Fatal("additional inbox used wrong route")
		}
		return serviceTestResponse(200, strings.ReplaceAll(string(encoded), "support@example.test", "tech@example.test")), nil
	})}
	if err := db.Exec("INSERT INTO go_service_mailbox(mailbox,started_at) VALUES(?,?)", additional.Config.Mailbox, now.Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	inboxWorker := &Server{DB: db, Logger: s.Logger, ServiceDesk: ServiceDeskConfig{Graph: additional, Inboxes: []*servicemail.Graph{g}}}
	for i := 0; i < 2; i++ {
		if err := inboxWorker.syncServiceMail(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	var independent int64
	if err := db.Table("go_service_inbound").Where("mailbox=?", additional.Config.Mailbox).Count(&independent).Error; err != nil || independent != 4 {
		t.Fatalf("additional inbox dedup: %d %v", independent, err)
	}
	var original serviceMailbox
	if err := db.Table("go_service_mailbox").Where("mailbox=?", mailbox).Take(&original).Error; err != nil || original.Cursor != checkpoint.Cursor {
		t.Fatal("additional inbox changed primary checkpoint")
	}
	testServiceMailRichMarkerPostgres(t, db, s, mailbox, threaded)
	testServiceMailVerificationPostgres(t, db, s, alice, now)
}

// Mail bodies are plain text: the staff rich marker is stripped, never rendered.
func testServiceMailRichMarkerPostgres(t *testing.T, db *gorm.DB, s *Server, mailbox string, threaded serviceInbound) {
	t.Helper()
	if threaded.SenderVerification != "unknown" {
		t.Fatalf("inbox without trusted authserv-id: %q", threaded.SenderVerification)
	}
	var reply serviceComment
	if err := db.Table("go_service_comment").Where("record_id=? AND body='Thread reply'", *threaded.RecordID).Take(&reply).Error; err != nil || reply.SenderVerification != "unknown" {
		t.Fatalf("unverified comment not marked: %q %v", reply.SenderVerification, err)
	}
	for _, row := range []serviceInbound{
		{MessageID: "rich-new", Subject: "Rich", Body: "<!--qdt-rich--><img src=x onerror=alert(1)>"},
		{MessageID: "rich-reply", Subject: threaded.Subject, ConversationID: threaded.ConversationID, Body: " <!--qdt-rich--><!--qdt-rich--><img src=x onerror=alert(1)>"},
	} {
		row.Mailbox, row.Sender, row.ReceivedAt, row.State = mailbox, threaded.Sender, time.Now().UTC(), "pending"
		if err := db.Table("go_service_inbound").Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := s.importServiceMail(context.Background()); err != nil {
		t.Fatal(err)
	}
	var bodies []string
	db.Raw("SELECT body FROM go_service_record WHERE body LIKE '%onerror%' UNION ALL SELECT body FROM go_service_comment WHERE body LIKE '%onerror%'").Scan(&bodies)
	if len(bodies) != 2 {
		t.Fatalf("rich mails not imported: %q", bodies)
	}
	for _, body := range bodies {
		if strings.Contains(body, servicemail.RichPrefix) {
			t.Fatalf("mail stored as rich text: %q", body)
		}
	}
}

func testServiceMailVerificationPostgres(t *testing.T, db *gorm.DB, s *Server, alice serviceContact, now time.Time) {
	t.Helper()
	box := "verified@example.test"
	msg := func(id, results string) map[string]any {
		m := map[string]any{"id": id, "conversationId": "conv-" + id, "subject": "Verify " + id, "from": map[string]any{"emailAddress": map[string]string{"address": alice.Email}}, "receivedDateTime": now, "body": map[string]string{"contentType": "text", "content": "Body " + id}}
		if results != "" {
			m["internetMessageHeaders"] = []map[string]string{{"name": "Authentication-Results", "value": results}}
		}
		return m
	}
	page, _ := json.Marshal(map[string]any{"value": []any{
		msg("forged", ""),
		msg("foreign", "evil.example; dmarc=pass header.from=example.test"),
		msg("trusted", "mx.example.test; spf=pass smtp.mailfrom=example.test; dmarc=pass (p=reject) header.from=example.test"),
		msg("failed", "mx.example.test; dkim=pass header.d=attacker.example; dmarc=fail header.from=example.test"),
	}, "@odata.deltaLink": "https://graph.microsoft.com/v1.0/users/verified@example.test/mailFolders/inbox/messages/delta?$deltatoken=x"})
	vg := &servicemail.Graph{Config: servicemail.Config{TenantID: "tenant", ClientID: "client", ClientSecret: "test-secret", Mailbox: box}, TrustedAuthServID: "mx.example.test"}
	vg.Client = &http.Client{Transport: serviceTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "login.microsoftonline.com" {
			return serviceTestResponse(200, `{"access_token":"test-token","expires_in":3600}`), nil
		}
		return serviceTestResponse(200, string(page)), nil
	})}
	vs := &Server{DB: db, Logger: s.Logger, ServiceDesk: ServiceDeskConfig{Graph: vg}}
	if err := db.Exec("INSERT INTO go_service_mailbox(mailbox,started_at) VALUES(?,?)", box, now.Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	var outboundBefore int64
	db.Table("go_service_outbound").Count(&outboundBefore)
	if err := vs.syncServiceMail(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := vs.importServiceMail(context.Background()); err != nil {
		t.Fatal(err)
	}
	state := func(id string) serviceInbound {
		t.Helper()
		var in serviceInbound
		if err := db.Table("go_service_inbound").Where("mailbox=? AND message_id=?", box, id).Take(&in).Error; err != nil {
			t.Fatal(err)
		}
		return in
	}
	want := map[string][2]string{"forged": {"review", "unknown"}, "foreign": {"review", "unknown"}, "trusted": {"imported", "pass"}, "failed": {"review", "fail"}}
	for id, w := range want {
		if in := state(id); in.State != w[0] || in.SenderVerification != w[1] || !in.VerificationEnforced {
			t.Fatalf("%s: state %q verification %q", id, in.State, in.SenderVerification)
		}
	}
	var outboundAfter int64
	db.Table("go_service_outbound").Count(&outboundAfter)
	if outboundAfter != outboundBefore+1 {
		t.Fatalf("unverified mail sent acknowledgements: %d", outboundAfter-outboundBefore)
	}
	var trustedRecord serviceRecord
	if err := db.Table("go_service_record").Where("id=?", *state("trusted").RecordID).Take(&trustedRecord).Error; err != nil || trustedRecord.SenderVerification != "pass" {
		t.Fatalf("verified ticket not marked: %+v %v", trustedRecord.SenderVerification, err)
	}
	app := fiber.New(fiber.Config{ErrorHandler: vs.handleError})
	app.Use(func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{Username: "mail-admin", IsSuperuser: c.Get("X-Role") == "admin"}, Role: &accounts.Role{}})
		return c.Next()
	})
	app.Get("/service_desk/mail/review/", serviceDeskAdminPermission, vs.serviceMailReviewList)
	app.Post("/service_desk/mail/review/:pk/approve/", serviceDeskAdminPermission, vs.serviceMailReviewDecide(true))
	app.Post("/service_desk/mail/review/:pk/reject/", serviceDeskAdminPermission, vs.serviceMailReviewDecide(false))
	call := func(method, path, role string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("X-Role", role)
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s %s: %d want %d %s", method, path, res.StatusCode, want, data)
		}
		return data
	}
	call("GET", "/service_desk/mail/review/", "reader", 403)
	var queue struct{ Results []serviceMailReview }
	json.Unmarshal(call("GET", "/service_desk/mail/review/", "admin", 200), &queue)
	if len(queue.Results) != 3 {
		t.Fatalf("review queue: %+v", queue.Results)
	}
	ids := map[string]int64{}
	for _, r := range queue.Results {
		if r.ContactID == nil || *r.ContactID != alice.ID || r.Sender != alice.Email || r.ReceivedAt.IsZero() {
			t.Fatalf("review row incomplete: %+v", r)
		}
		ids[r.Subject] = r.ID
	}
	call("POST", fmt.Sprintf("/service_desk/mail/review/%d/approve/", ids["Verify forged"]), "reader", 403)
	var approved struct {
		State    string `json:"state"`
		RecordID *int64 `json:"record_id"`
	}
	json.Unmarshal(call("POST", fmt.Sprintf("/service_desk/mail/review/%d/approve/", ids["Verify forged"]), "admin", 200), &approved)
	if approved.State != "imported" || approved.RecordID == nil {
		t.Fatalf("approval did not import: %+v", approved)
	}
	var approvedRecord serviceRecord
	if err := db.Table("go_service_record").Where("id=?", *approved.RecordID).Take(&approvedRecord).Error; err != nil || approvedRecord.SenderVerification != "approved" {
		t.Fatal("approved ticket not marked")
	}
	call("POST", fmt.Sprintf("/service_desk/mail/review/%d/approve/", ids["Verify forged"]), "admin", 404)
	call("POST", fmt.Sprintf("/service_desk/mail/review/%d/reject/", ids["Verify foreign"]), "admin", 200)
	if in := state("foreign"); in.State != "rejected" || in.RecordID != nil {
		t.Fatal("rejected mail imported")
	}
	if err := vs.importServiceMail(context.Background()); err != nil {
		t.Fatal(err)
	}
	if in := state("failed"); in.State != "review" {
		t.Fatal("queued mail imported without approval")
	}
	var audits int64
	db.Table("logs_auditlog").Where("username='mail-admin' AND message LIKE 'Unverified inbound email%'").Count(&audits)
	if audits != 2 {
		t.Fatalf("review decisions not audited: %d", audits)
	}
}
