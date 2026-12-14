package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/Janqu/qdt-rmm-go/internal/servicemail"
	"github.com/gofiber/fiber/v3"
	nethtml "golang.org/x/net/html"
	"gorm.io/gorm"
)

// QDT Team (team.qdt.computer) integration: tasks for tickets and automatic
// time bookings. The RMM calls Team's REST API with a scoped service token
// ("qdtk_…", scopes tasks, timebookings, directory); the token never leaves
// the server. Bookings are idempotent in Team by externalSystem/externalId.

const (
	teamExternalSystem = "qdt-rmm"
	teamSettingsTable  = "go_team_settings"
)

var teamTokenPattern = regexp.MustCompile(`^qdtk_[A-Za-z0-9]{40}$`)

type teamSettings struct {
	Enabled bool
	BaseURL string
	Token   string // plaintext after loadTeamSettings
	RMMURL  string
}

func loadTeamSettings(db *gorm.DB) (teamSettings, error) {
	var row struct {
		Enabled                bool
		BaseURL, Token, RMMURL string
	}
	if err := db.Raw("SELECT enabled,base_url,token,rmm_url FROM go_team_settings WHERE id=1").Scan(&row).Error; err != nil {
		return teamSettings{}, err
	}
	token := ""
	if row.Token != "" {
		plain, err := openSecret(teamSettingsTable, 1, "token", row.Token)
		if err != nil {
			return teamSettings{}, err
		}
		token = plain
	}
	return teamSettings{Enabled: row.Enabled, BaseURL: row.BaseURL, Token: token, RMMURL: row.RMMURL}, nil
}

// teamClient speaks to Team's /api/v1. No redirects: a redirect would carry
// the token elsewhere.
type teamClient struct {
	base  string
	token string
	http  *http.Client
}

var teamHTTP = &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func newTeamClient(s teamSettings) (*teamClient, error) {
	if !s.Enabled || s.BaseURL == "" || s.Token == "" {
		return nil, fiber.NewError(409, "Die Anbindung an QDT Team ist nicht eingerichtet.")
	}
	return &teamClient{base: strings.TrimRight(s.BaseURL, "/") + "/api/v1", token: s.Token, http: teamHTTP}, nil
}

// teamError is a non-2xx answer of Team.
type teamError struct {
	Status int
	Body   string
}

func (e *teamError) Error() string {
	return fmt.Sprintf("QDT Team antwortet %d: %s", e.Status, e.Body)
}

func (t *teamClient) do(ctx context.Context, method, path string, in, out any) (int, error) {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, t.base+path, body)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+t.token)
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := t.http.Do(req)
	if err != nil {
		return 0, fmt.Errorf("QDT Team nicht erreichbar: %w", err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return res.StatusCode, &teamError{Status: res.StatusCode, Body: teamErrorText(data)}
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return res.StatusCode, fmt.Errorf("QDT Team: unerwartete Antwort: %w", err)
		}
	}
	return res.StatusCode, nil
}

// teamErrorText keeps Team's own message short.
func teamErrorText(data []byte) string {
	var m map[string]any
	if json.Unmarshal(data, &m) == nil {
		for _, k := range []string{"message", "error", "detail", "code"} {
			if s, ok := m[k].(string); ok && s != "" {
				return serviceRMMText(s, 300)
			}
		}
	}
	return serviceRMMText(string(data), 300)
}

type teamDirectoryUser struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

// directory maps lower-case e-mail to Team user.
func (t *teamClient) directory(ctx context.Context) (map[string]teamDirectoryUser, error) {
	var out struct {
		Data []teamDirectoryUser `json:"data"`
	}
	if _, err := t.do(ctx, "GET", "/auth/directory", nil, &out); err != nil {
		return nil, err
	}
	users := make(map[string]teamDirectoryUser, len(out.Data))
	for _, u := range out.Data {
		if u.Email != "" {
			users[strings.ToLower(strings.TrimSpace(u.Email))] = u
		}
	}
	return users, nil
}

type teamTask struct {
	ID             int64      `json:"id"`
	Title          string     `json:"title"`
	Description    string     `json:"description"`
	Status         string     `json:"status"`
	Priority       string     `json:"priority"`
	DueAt          *time.Time `json:"dueAt"`
	AssigneeID     *int64     `json:"assigneeId"`
	AssigneeName   string     `json:"assigneeName"`
	ExternalSystem string     `json:"externalSystem"`
	ExternalID     string     `json:"externalId"`
	CompletedAt    *time.Time `json:"completedAt"`
	CreatedAt      time.Time  `json:"createdAt"`
}

func (t *teamClient) ticketTasks(ctx context.Context, ticket int64) ([]teamTask, error) {
	ref := strconv.FormatInt(ticket, 10)
	q := url.Values{"externalSystem": {teamExternalSystem}, "externalId": {ref}, "scope": {"all"}, "pageSize": {"100"}}
	var out struct {
		Data []teamTask `json:"data"`
	}
	if _, err := t.do(ctx, "GET", "/tasks?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	// Check the pair again so a filter bug in Team never shows tasks of
	// another ticket here.
	tasks := []teamTask{}
	for _, task := range out.Data {
		if task.ExternalSystem == teamExternalSystem && task.ExternalID == ref {
			tasks = append(tasks, task)
		}
	}
	return tasks, nil
}

func (s *Server) registerServiceTeam(app *fiber.App) {
	app.Get("/service_desk/team/settings/", s.authenticate, serviceDeskAdminPermission, s.teamSettingsGet)
	app.Put("/service_desk/team/settings/", s.authenticate, serviceDeskAdminPermission, s.teamSettingsPut)
	app.Post("/service_desk/team/test/", s.authenticate, serviceDeskAdminPermission, s.teamTest)
	app.Get("/service_desk/team/organizations/", s.authenticate, serviceDeskAdminPermission, s.teamOrganizations)
	app.Get("/service_desk/team/customers/", s.authenticate, serviceDeskAdminPermission, s.teamCustomers)
	app.Put("/service_desk/team/customers/", s.authenticate, serviceDeskAdminPermission, s.teamCustomerPut)
	app.Get("/service_desk/team/sync/", s.authenticate, serviceDeskAdminPermission, s.teamSyncStatus)
	app.Post("/service_desk/team/sync/retry/", s.authenticate, serviceDeskAdminPermission, s.teamSyncRetry)
	ticket := "/service_desk/:kind/:pk<regex(^[0-9]+$)>/"
	app.Get(ticket+"team/", s.authenticate, serviceRecordReadPermission, s.ticketTeam)
	app.Post(ticket+"team/tasks/", s.authenticate, serviceRecordWritePermission, s.ticketTeamTaskCreate)
	app.Patch(ticket+"team/tasks/:task<regex(^[0-9]+$)>/", s.authenticate, serviceRecordWritePermission, s.ticketTeamTaskUpdate)
	app.Post(ticket+"handover/", s.authenticate, serviceRecordWritePermission, s.ticketHandover)
}

// ---------------------------------------------------------------- settings

func (s *Server) teamSettingsGet(c fiber.Ctx) error {
	var row struct {
		Enabled                bool
		BaseURL, Token, RMMURL string
		UpdatedAt              *time.Time
		UpdatedBy              string
	}
	if err := s.DB.WithContext(c.Context()).Raw("SELECT enabled,base_url,token,rmm_url,updated_at,updated_by FROM go_team_settings WHERE id=1").Scan(&row).Error; err != nil {
		return err
	}
	return c.JSON(fiber.Map{"enabled": row.Enabled, "base_url": row.BaseURL, "rmm_url": row.RMMURL, "token_set": row.Token != "", "updated_at": row.UpdatedAt, "updated_by": row.UpdatedBy})
}

// validTeamURL accepts an https origin without path, query or credentials.
func validTeamURL(raw string) (string, bool) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return "", true
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	return "https://" + u.Host, true
}

func (s *Server) teamSettingsPut(c fiber.Ctx) error {
	var in struct {
		Enabled bool    `json:"enabled"`
		BaseURL string  `json:"base_url"`
		RMMURL  string  `json:"rmm_url"`
		Token   *string `json:"token"` // nil keeps, "" clears
	}
	if len(c.Body()) > 4096 || json.Unmarshal(c.Body(), &in) != nil {
		return fiber.NewError(400, "Ungültige Einstellungen.")
	}
	base, ok := validTeamURL(in.BaseURL)
	rmm, ok2 := validTeamURL(in.RMMURL)
	if !ok || !ok2 {
		return fiber.NewError(400, "Adressen müssen https://host ohne Pfad sein.")
	}
	actor := principal(c).User.Username
	set := map[string]any{"enabled": in.Enabled, "base_url": base, "rmm_url": rmm, "updated_at": time.Now().UTC(), "updated_by": actor}
	if in.Token != nil {
		token := strings.TrimSpace(*in.Token)
		if token != "" && !teamTokenPattern.MatchString(token) {
			return fiber.NewError(400, "Der Token hat nicht das Format qdtk_… (Team → Administration → API-Tokens).")
		}
		set["token"] = ""
		if token != "" {
			sealed, err := sealSecret(teamSettingsTable, 1, "token", token)
			if err != nil {
				return err
			}
			set["token"] = sealed
		}
	}
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var hasToken bool
		if err := tx.Raw("SELECT token<>'' FROM go_team_settings WHERE id=1 FOR UPDATE").Scan(&hasToken).Error; err != nil {
			return err
		}
		if t, changed := set["token"].(string); changed {
			hasToken = t != ""
		}
		if in.Enabled && (base == "" || !hasToken) {
			return fiber.NewError(400, "Zum Einschalten Team-Adresse und Token angeben.")
		}
		if err := tx.Table("go_team_settings").Where("id=1").Updates(set).Error; err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: actor, ObjectType: "service_desk", Action: "modify", Message: "QDT Team integration settings changed", AfterValue: map[string]any{"enabled": in.Enabled, "base_url": base, "rmm_url": rmm, "token_changed": in.Token != nil}})
	})
	if err != nil {
		return err
	}
	return s.teamSettingsGet(c)
}

// teamTest checks address and token with the token's own user.
func (s *Server) teamTest(c fiber.Ctx) error {
	settings, err := loadTeamSettings(s.DB.WithContext(c.Context()))
	if err != nil {
		return err
	}
	settings.Enabled = true // testing comes before switching it on
	client, err := newTeamClient(settings)
	if err != nil {
		return err
	}
	var me struct {
		ID    int64  `json:"id"`
		Name  string `json:"name"`
		Email string `json:"email"`
	}
	if _, err := client.do(c.Context(), "GET", "/auth/me", nil, &me); err != nil {
		return teamFiberError(err)
	}
	users, err := client.directory(c.Context())
	if err != nil {
		return teamFiberError(err)
	}
	return c.JSON(fiber.Map{"user": me, "directory_users": len(users)})
}

// teamFiberError turns a Team failure into a 502 with Team's reason.
func teamFiberError(err error) error {
	var te *teamError
	if errors.As(err, &te) {
		switch te.Status {
		case 401:
			return fiber.NewError(502, "QDT Team lehnt den Token ab (abgelaufen oder widerrufen).")
		case 403:
			return fiber.NewError(502, "Dem Team-Token fehlt die Berechtigung: "+te.Body)
		case 404:
			return fiber.NewError(404, "In QDT Team nicht gefunden.")
		}
		return fiber.NewError(502, te.Error())
	}
	var fe *fiber.Error
	if errors.As(err, &fe) {
		return err
	}
	return fiber.NewError(502, err.Error())
}

func (s *Server) teamClientFor(c fiber.Ctx) (*teamClient, error) {
	settings, err := loadTeamSettings(s.DB.WithContext(c.Context()))
	if err != nil {
		return nil, err
	}
	return newTeamClient(settings)
}

func (s *Server) teamOrganizations(c fiber.Ctx) error {
	client, err := s.teamClientFor(c)
	if err != nil {
		return err
	}
	search := strings.TrimSpace(c.Query("search"))
	if len(search) > 100 {
		return fiber.NewError(400, "Suchtext zu lang.")
	}
	var out struct {
		Data []struct {
			ID         int64  `json:"id"`
			Name       string `json:"name"`
			CustomerNo string `json:"customerNo"`
		} `json:"data"`
	}
	if _, err := client.do(c.Context(), "GET", "/organizations?"+url.Values{"search": {search}, "pageSize": {"25"}}.Encode(), nil, &out); err != nil {
		return teamFiberError(err)
	}
	return c.JSON(out.Data)
}

func (s *Server) teamCustomers(c fiber.Ctx) error {
	rows := []struct {
		ClientID         int64  `json:"client_id"`
		ClientName       string `json:"client_name"`
		OrganizationID   *int64 `json:"organization_id"`
		OrganizationName string `json:"organization_name"`
		Blocked          int64  `json:"blocked"`
	}{}
	err := s.DB.WithContext(c.Context()).Raw(`SELECT c.id AS client_id,c.name AS client_name,m.organization_id,COALESCE(m.organization_name,'') AS organization_name,
 (SELECT count(*) FROM go_team_booking b JOIN go_service_record r ON r.id=b.record_id JOIN clients_site st ON st.id=r.site_id WHERE st.client_id=c.id AND b.state='blocked') AS blocked
 FROM clients_client c LEFT JOIN go_team_customer m ON m.client_id=c.id ORDER BY c.name,c.id`).Scan(&rows).Error
	if err != nil {
		return err
	}
	return c.JSON(rows)
}

func (s *Server) teamCustomerPut(c fiber.Ctx) error {
	var in struct {
		ClientID         int64  `json:"client_id"`
		OrganizationID   int64  `json:"organization_id"` // 0 removes the mapping
		OrganizationName string `json:"organization_name"`
	}
	if len(c.Body()) > 2048 || json.Unmarshal(c.Body(), &in) != nil || in.ClientID < 1 || in.OrganizationID < 0 {
		return fiber.NewError(400, "Kunde und Organisation angeben.")
	}
	in.OrganizationName = serviceRMMText(in.OrganizationName, 200)
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var exists int64
		if err := tx.Table("clients_client").Where("id=?", in.ClientID).Count(&exists).Error; err != nil {
			return err
		}
		if exists != 1 {
			return fiber.NewError(404, "Kunde nicht gefunden.")
		}
		if in.OrganizationID == 0 {
			if err := tx.Exec("DELETE FROM go_team_customer WHERE client_id=?", in.ClientID).Error; err != nil {
				return err
			}
		} else {
			if err := tx.Exec(`INSERT INTO go_team_customer(client_id,organization_id,organization_name) VALUES(?,?,?)
 ON CONFLICT (client_id) DO UPDATE SET organization_id=EXCLUDED.organization_id,organization_name=EXCLUDED.organization_name`, in.ClientID, in.OrganizationID, in.OrganizationName).Error; err != nil {
				return err
			}
			// Bookings waiting for this customer go out on the next run.
			if err := tx.Exec(`UPDATE go_team_booking b SET state='pending',attempts=0,next_at=now(),error='' FROM go_service_record r, clients_site st
 WHERE b.state='blocked' AND r.id=b.record_id AND st.id=r.site_id AND st.client_id=?`, in.ClientID).Error; err != nil {
				return err
			}
		}
		return audit.Write(tx, audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "modify", Message: "QDT Team customer mapping changed", AfterValue: map[string]any{"client_id": in.ClientID, "organization_id": in.OrganizationID}})
	})
	if err != nil {
		return err
	}
	return s.teamCustomers(c)
}

func (s *Server) teamSyncStatus(c fiber.Ctx) error {
	db := s.DB.WithContext(c.Context())
	counts := []struct {
		State string `json:"state"`
		Count int64  `json:"count"`
	}{}
	if err := db.Raw("SELECT state,count(*) AS count FROM go_team_booking GROUP BY state ORDER BY state").Scan(&counts).Error; err != nil {
		return err
	}
	problems := []struct {
		Kind     string     `json:"kind"`
		RefID    int64      `json:"ref_id"`
		RecordID int64      `json:"record_id"`
		State    string     `json:"state"`
		Error    string     `json:"error"`
		Attempts int        `json:"attempts"`
		NextAt   *time.Time `json:"next_at"`
	}{}
	if err := db.Raw("SELECT kind,ref_id,record_id,state,error,attempts,next_at FROM go_team_booking WHERE state IN ('error','blocked') ORDER BY next_at DESC LIMIT 100").Scan(&problems).Error; err != nil {
		return err
	}
	return c.JSON(fiber.Map{"counts": counts, "problems": problems})
}

func (s *Server) teamSyncRetry(c fiber.Ctx) error {
	if err := s.DB.WithContext(c.Context()).Exec("UPDATE go_team_booking SET state='pending',attempts=0,next_at=now() WHERE state IN ('error','blocked')").Error; err != nil {
		return err
	}
	return c.SendStatus(204)
}

// ---------------------------------------------------------------- ticket

type teamBookingState struct {
	Kind          string     `json:"kind"`
	RefID         int64      `json:"ref_id"`
	State         string     `json:"state"`
	Error         string     `json:"error"`
	TeamBookingID *int64     `json:"team_booking_id"`
	SyncedAt      *time.Time `json:"synced_at"`
}

func serviceTicketOnly(r serviceRecord) error {
	if r.Kind != "tickets" {
		return fiber.NewError(405, "Nur für Tickets.")
	}
	return nil
}

// ticketTeam: Team tasks of the ticket and the booking state of its times.
func (s *Server) ticketTeam(c fiber.Ctx) error {
	db := s.DB.WithContext(c.Context())
	r, err := serviceLoad(db, c, false)
	if err == nil {
		err = serviceTicketOnly(r)
	}
	if err != nil {
		return err
	}
	settings, err := loadTeamSettings(db)
	if err != nil {
		return err
	}
	bookings := []teamBookingState{}
	if err := db.Raw("SELECT kind,ref_id,state,error,team_booking_id,synced_at FROM go_team_booking WHERE record_id=? ORDER BY kind,ref_id", r.ID).Scan(&bookings).Error; err != nil {
		return err
	}
	var mapped int64
	if err := db.Raw("SELECT count(*) FROM go_team_customer m JOIN clients_site st ON st.client_id=m.client_id WHERE st.id=?", r.SiteID).Scan(&mapped).Error; err != nil {
		return err
	}
	result := fiber.Map{"enabled": settings.Enabled && settings.Token != "", "base_url": settings.BaseURL, "customer_mapped": mapped == 1, "bookings": bookings, "tasks": []teamTask{}}
	client, err := newTeamClient(settings)
	if err != nil {
		return c.JSON(result)
	}
	tasks, err := client.ticketTasks(c.Context(), r.ID)
	if err != nil {
		// The ticket stays usable when Team is down; the UI shows the reason.
		result["tasks_error"] = teamFiberError(err).Error()
		return c.JSON(result)
	}
	result["tasks"] = tasks
	return c.JSON(result)
}

type teamTaskInput struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	AssigneeID  int64  `json:"assignee_id"` // RMM user, 0 = nobody
	DueAt       string `json:"due_at"`      // RFC 3339 or ""
	Priority    string `json:"priority"`
}

// createTeamTask creates a Team task for ticket r. The assignee is an RMM
// user with access to the ticket's site, matched in Team by e-mail.
func (s *Server) createTeamTask(ctx context.Context, db *gorm.DB, r serviceRecord, in teamTaskInput) (teamTask, error) {
	var task teamTask
	in.Title = strings.TrimSpace(in.Title)
	in.Description = strings.TrimSpace(in.Description)
	if in.Title == "" || len([]rune(in.Title)) > 200 || len([]rune(in.Description)) > 5000 {
		return task, fiber.NewError(400, "Titel (1–200 Zeichen) und Beschreibung (bis 5000) prüfen.")
	}
	if in.Priority == "" {
		in.Priority = "normal"
	}
	switch in.Priority {
	case "low", "normal", "high", "urgent":
	default:
		return task, fiber.NewError(400, "Ungültige Priorität.")
	}
	settings, err := loadTeamSettings(db)
	if err != nil {
		return task, err
	}
	client, err := newTeamClient(settings)
	if err != nil {
		return task, err
	}
	body := map[string]any{
		"title": in.Title, "description": in.Description, "priority": in.Priority, "status": "open",
		"externalSystem": teamExternalSystem, "externalId": strconv.FormatInt(r.ID, 10),
	}
	if settings.RMMURL != "" {
		link := fmt.Sprintf("%s/tickets?ticket=%d&view=all", settings.RMMURL, r.ID)
		body["externalUrl"] = link
		body["description"] = strings.TrimSpace(fmt.Sprintf("%s\n\nRMM-Ticket #%d: %s", in.Description, r.ID, link))
	}
	if in.DueAt != "" {
		due, err := time.Parse(time.RFC3339, in.DueAt)
		if err != nil {
			return task, fiber.NewError(400, "Fälligkeit als Datum mit Uhrzeit angeben.")
		}
		body["dueAt"] = due.UTC().Format(time.RFC3339)
	}
	if in.AssigneeID > 0 {
		user, err := serviceAssignable(db, in.AssigneeID, r.SiteID)
		if err != nil {
			return task, err
		}
		users, err := client.directory(ctx)
		if err != nil {
			return task, teamFiberError(err)
		}
		member, ok := users[strings.ToLower(strings.TrimSpace(user.Email))]
		if !ok || user.Email == "" {
			return task, fiber.NewError(409, fmt.Sprintf("%s hat in QDT Team kein Konto mit der E-Mail %q.", user.Username, user.Email))
		}
		body["assigneeId"] = member.ID
	}
	var org int64
	if err := db.Raw("SELECT m.organization_id FROM go_team_customer m JOIN clients_site st ON st.client_id=m.client_id WHERE st.id=?", r.SiteID).Scan(&org).Error; err != nil {
		return task, err
	}
	if org > 0 {
		body["organizationId"] = org
	}
	if _, err := client.do(ctx, "POST", "/tasks", body, &task); err != nil {
		return task, teamFiberError(err)
	}
	return task, nil
}

func (s *Server) ticketTeamTaskCreate(c fiber.Ctx) error {
	var in teamTaskInput
	if len(c.Body()) > 16384 || json.Unmarshal(c.Body(), &in) != nil {
		return fiber.NewError(400, "Ungültige Aufgabe.")
	}
	db := s.DB.WithContext(c.Context())
	r, err := serviceLoad(db, c, false)
	if err == nil {
		err = serviceTicketOnly(r)
	}
	if err != nil {
		return err
	}
	task, err := s.createTeamTask(c.Context(), db, r, in)
	if err != nil {
		return err
	}
	if err := audit.Write(db, audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "add", Message: "QDT Team task created", AfterValue: map[string]any{"id": r.ID, "team_task_id": task.ID}}); err != nil {
		return err
	}
	return c.Status(201).JSON(task)
}

// ticketTeamTaskUpdate changes the status of a Team task of this ticket.
func (s *Server) ticketTeamTaskUpdate(c fiber.Ctx) error {
	var in struct {
		Status string `json:"status"`
	}
	if len(c.Body()) > 1024 || json.Unmarshal(c.Body(), &in) != nil {
		return fiber.NewError(400, "Ungültige Änderung.")
	}
	switch in.Status {
	case "open", "in_progress", "blocked", "done", "cancelled":
	default:
		return fiber.NewError(400, "Status muss open, in_progress, blocked, done oder cancelled sein.")
	}
	taskID, err := strconv.ParseInt(c.Params("task"), 10, 64)
	if err != nil || taskID < 1 {
		return fiber.ErrNotFound
	}
	db := s.DB.WithContext(c.Context())
	r, err := serviceLoad(db, c, false)
	if err == nil {
		err = serviceTicketOnly(r)
	}
	if err != nil {
		return err
	}
	client, err := s.teamClientFor(c)
	if err != nil {
		return err
	}
	var task teamTask
	if _, err := client.do(c.Context(), "GET", fmt.Sprintf("/tasks/%d", taskID), nil, &task); err != nil {
		return teamFiberError(err)
	}
	// The ticket permission covers only the tasks of this ticket.
	if task.ExternalSystem != teamExternalSystem || task.ExternalID != strconv.FormatInt(r.ID, 10) {
		return fiber.ErrNotFound
	}
	if _, err := client.do(c.Context(), "PATCH", fmt.Sprintf("/tasks/%d", taskID), map[string]any{"status": in.Status}, &task); err != nil {
		return teamFiberError(err)
	}
	if err := audit.Write(db, audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "modify", Message: "QDT Team task changed", AfterValue: map[string]any{"id": r.ID, "team_task_id": taskID, "status": in.Status}}); err != nil {
		return err
	}
	return c.JSON(task)
}

// ticketHandover assigns the ticket to a colleague with an internal handover
// note that mentions them (mail and watcher), optionally with a Team task.
func (s *Server) ticketHandover(c fiber.Ctx) error {
	var in struct {
		AssigneeID      int64  `json:"assignee_id"`
		Note            string `json:"note"`
		ExpectedVersion int64  `json:"expected_version"`
		Task            *struct {
			Title string `json:"title"`
			DueAt string `json:"due_at"`
		} `json:"task"`
	}
	if len(c.Body()) > 16384 || json.Unmarshal(c.Body(), &in) != nil || in.AssigneeID < 1 || in.ExpectedVersion < 1 {
		return fiber.NewError(400, "Kollege und Ticketversion angeben.")
	}
	in.Note = strings.TrimSpace(in.Note)
	if in.Note == "" || len([]rune(in.Note)) > 5000 {
		return fiber.NewError(400, "Eine Übergabenotiz (bis 5000 Zeichen) ist nötig.")
	}
	actor := principal(c).User.Username
	var r serviceRecord
	var target string
	db := s.DB.WithContext(c.Context())
	err := db.Transaction(func(tx *gorm.DB) error {
		var err error
		if r, err = serviceLoad(tx, c, true); err != nil {
			return err
		}
		if err = serviceTicketOnly(r); err != nil {
			return err
		}
		if r.Version != in.ExpectedVersion {
			return fiber.NewError(409, "Das Ticket wurde zwischenzeitlich geändert. Bitte neu laden.")
		}
		user, err := serviceAssignable(tx, in.AssigneeID, r.SiteID)
		if err != nil {
			return err
		}
		target = user.Username
		now := time.Now().UTC()
		body := fmt.Sprintf("Übergabe an @%s:\n\n%s", user.Username, in.Note)
		comment := serviceComment{RecordID: r.ID, Body: body, Author: actor, CreatedAt: now}
		if err := tx.Table("go_service_comment").Create(&comment).Error; err != nil {
			return err
		}
		if err := recordMentions(tx, r, comment.ID, actor, body); err != nil {
			return err
		}
		if err := tx.Table("go_service_record").Where("id=?", r.ID).Updates(map[string]any{"assignee_id": user.ID, "version": r.Version + 1, "updated_at": now}).Error; err != nil {
			return err
		}
		if err := serviceWatchEvent(tx, r.ID, actor, fmt.Sprintf("Übergeben an %s von %s", user.Username, actor)); err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: actor, ObjectType: "service_desk", Action: "modify", Message: "Ticket handed over", AfterValue: map[string]any{"id": r.ID, "assignee_id": user.ID, "comment_id": comment.ID}})
	})
	if err != nil {
		return err
	}
	result := fiber.Map{"assignee": target, "version": r.Version + 1}
	if in.Task != nil {
		title := strings.TrimSpace(in.Task.Title)
		if title == "" {
			title = serviceRMMText(fmt.Sprintf("Ticket #%d: %s", r.ID, r.Title), 200)
		}
		// The handover stands even if Team fails; the UI shows task_error.
		task, err := s.createTeamTask(c.Context(), db, r, teamTaskInput{Title: title, Description: in.Note, AssigneeID: in.AssigneeID, DueAt: in.Task.DueAt})
		if err != nil {
			result["task_error"] = err.Error()
		} else {
			result["task"] = task
		}
	}
	return c.JSON(result)
}

// ---------------------------------------------------------------- booking sync

type teamBookingSource struct {
	RecordID    int64
	Minutes     int
	Description string
	Author      string
	Email       string
	Title       string
	WorkDate    string
	CreatedAt   time.Time
	OrgID       int64
}

// SyncTeamBookings books queued RMM times in Team (go_team_booking, filled by
// the triggers of migration 154). Each row is leased for 10 minutes so
// parallel API units do not book the same time at once; Team is idempotent
// by externalId, so a lost lease only repeats the same upsert.
func (s *Server) SyncTeamBookings(ctx context.Context) error {
	db := s.DB.WithContext(ctx)
	settings, err := loadTeamSettings(db)
	if err != nil || !settings.Enabled || settings.Token == "" {
		return err
	}
	client, err := newTeamClient(settings)
	if err != nil {
		return nil
	}
	var due []struct {
		Kind     string
		RefID    int64
		Attempts int
		NextAt   time.Time
	}
	// ponytail: 20 per run; raise the limit if a backlog ever builds up.
	if err := db.Raw(`UPDATE go_team_booking SET next_at=now()+interval '10 minutes' WHERE (kind,ref_id) IN
 (SELECT kind,ref_id FROM go_team_booking WHERE state IN ('pending','error') AND next_at<=now() ORDER BY next_at LIMIT 20 FOR UPDATE SKIP LOCKED)
 RETURNING kind,ref_id,attempts,next_at`).Scan(&due).Error; err != nil || len(due) == 0 {
		return err
	}
	var users map[string]teamDirectoryUser
	var errs []error
	for _, row := range due {
		state, bookingID, message := syncTeamBooking(ctx, db, client, &users, row.Kind, row.RefID)
		set := map[string]any{"state": state, "error": serviceRMMText(message, 500), "attempts": row.Attempts + 1}
		switch state {
		case "synced", "deleted":
			set["synced_at"], set["attempts"] = time.Now().UTC(), 0
			if bookingID > 0 {
				set["team_booking_id"] = bookingID
			}
		case "error":
			// 1, 2, 4 … minutes, at most 6 hours.
			set["next_at"] = time.Now().UTC().Add(min(time.Minute<<min(row.Attempts, 9), 6*time.Hour))
		}
		// A change during the run re-queued the row (next_at=now()): keep that.
		if err := db.Table("go_team_booking").Where("kind=? AND ref_id=? AND next_at=?", row.Kind, row.RefID, row.NextAt).Updates(set).Error; err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func syncTeamBooking(ctx context.Context, db *gorm.DB, client *teamClient, users *map[string]teamDirectoryUser, kind string, ref int64) (state string, bookingID int64, message string) {
	external := fmt.Sprintf("%s-%d", kind, ref)
	query := `SELECT e.record_id,e.minutes,e.description,e.author,COALESCE(u.email,'') AS email,r.title,e.work_date::text AS work_date,e.created_at,COALESCE(m.organization_id,0) AS org_id
 FROM go_service_time_entry e JOIN go_service_record r ON r.id=e.record_id JOIN clients_site st ON st.id=r.site_id
 LEFT JOIN go_team_customer m ON m.client_id=st.client_id LEFT JOIN accounts_user u ON u.username=e.author WHERE e.id=?`
	if kind == "comment" {
		query = `SELECT c.record_id,c.minutes,c.body AS description,c.author,COALESCE(u.email,'') AS email,r.title,(c.created_at AT TIME ZONE 'UTC')::date::text AS work_date,c.created_at,COALESCE(m.organization_id,0) AS org_id
 FROM go_service_comment c JOIN go_service_record r ON r.id=c.record_id JOIN clients_site st ON st.id=r.site_id
 LEFT JOIN go_team_customer m ON m.client_id=st.client_id LEFT JOIN accounts_user u ON u.username=c.author WHERE c.id=?`
	}
	var src teamBookingSource
	res := db.Raw(query, ref).Scan(&src)
	if res.Error != nil {
		return "error", 0, res.Error.Error()
	}
	if res.RowsAffected == 0 || src.Minutes <= 0 {
		_, err := client.do(ctx, "DELETE", "/time-bookings/external/"+teamExternalSystem+"/"+external, nil, nil)
		var te *teamError
		if err == nil || (errors.As(err, &te) && te.Status == 404) {
			return "deleted", 0, ""
		}
		return teamSyncFailure(err)
	}
	if src.OrgID == 0 {
		return "blocked", 0, "Der Kunde des Tickets ist keiner Team-Organisation zugeordnet."
	}
	if *users == nil {
		directory, err := client.directory(ctx)
		if err != nil {
			return teamSyncFailure(err)
		}
		*users = directory
	}
	member, ok := (*users)[strings.ToLower(strings.TrimSpace(src.Email))]
	if !ok || src.Email == "" {
		return "blocked", 0, fmt.Sprintf("%s hat in QDT Team kein Konto mit der E-Mail %q.", src.Author, src.Email)
	}
	start, end := teamBookingSpan(src)
	text := src.Description
	if kind == "comment" {
		text = teamCommentText(text)
	}
	description := []rune(strings.TrimSpace(fmt.Sprintf("RMM #%d %s: %s", src.RecordID, src.Title, strings.Join(strings.Fields(text), " "))))
	if len(description) > 1000 {
		description = append(description[:999], '…')
	}
	body := map[string]any{
		"start": start.Format(time.RFC3339), "end": end.Format(time.RFC3339), "description": string(description), "billable": true,
		"userId": member.ID, "customerId": src.OrgID, "externalSystem": teamExternalSystem, "externalId": external,
	}
	var out struct {
		ID int64 `json:"id"`
	}
	if _, err := client.do(ctx, "POST", "/time-bookings", body, &out); err != nil {
		return teamSyncFailure(err)
	}
	return "synced", out.ID, ""
}

// teamCommentText is the visible text of a comment; staff rich text is HTML
// behind servicemail.RichPrefix.
func teamCommentText(body string) string {
	if !strings.HasPrefix(body, servicemail.RichPrefix) {
		return body
	}
	doc, err := nethtml.Parse(strings.NewReader(strings.TrimPrefix(body, servicemail.RichPrefix)))
	if err != nil {
		return ""
	}
	var out strings.Builder
	var walk func(*nethtml.Node)
	walk = func(n *nethtml.Node) {
		if n.Type == nethtml.TextNode {
			out.WriteString(n.Data + " ")
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return out.String()
}

// teamBookingSpan ends a booking when it was written if that was on the work
// day, else at 17:00 UTC of the work day; it starts Minutes earlier.
func teamBookingSpan(src teamBookingSource) (time.Time, time.Time) {
	end := src.CreatedAt.UTC().Truncate(time.Minute)
	if day, err := time.Parse("2006-01-02", src.WorkDate); err == nil && end.Format("2006-01-02") != src.WorkDate {
		end = day.Add(17 * time.Hour)
	}
	return end.Add(-time.Duration(src.Minutes) * time.Minute), end
}

// teamSyncFailure: refusals a retry cannot fix (validation, billed booking,
// permission) block the row until someone retries by hand.
func teamSyncFailure(err error) (string, int64, string) {
	var te *teamError
	if errors.As(err, &te) && te.Status >= 400 && te.Status < 500 && te.Status != 401 && te.Status != 408 && te.Status != 429 {
		return "blocked", 0, te.Error()
	}
	return "error", 0, err.Error()
}
