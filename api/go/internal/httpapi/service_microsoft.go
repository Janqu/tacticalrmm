package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/servicemail"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"golang.org/x/sys/unix"
)

const microsoftGraphApp = "00000003-0000-0000-c000-000000000000"
const microsoftMailRead = "810c84a8-4a9e-49e6-bf7d-12d183f40d01"
const microsoftMailSend = "b633e1c5-b582-4048-a93e-9f11b44c7e96"

var microsoftTenant = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]{0,252}$`)
var microsoftCode = regexp.MustCompile(`\bcode ([A-Z0-9-]{6,20})\b`)

type serviceMicrosoftView struct {
	ID         string    `json:"id"`
	State      string    `json:"state"`
	Code       string    `json:"code,omitempty"`
	LoginURL   string    `json:"login_url,omitempty"`
	ConsentURL string    `json:"consent_url,omitempty"`
	AppID      string    `json:"app_id,omitempty"`
	TenantID   string    `json:"tenant_id,omitempty"`
	Mailbox    string    `json:"mailbox"`
	Error      string    `json:"error,omitempty"`
	ExpiresAt  time.Time `json:"expires_at"`
}

type serviceMicrosoftJob struct {
	view     serviceMicrosoftView
	owner    int64
	version  int64
	finish   chan struct{}
	done     chan struct{}
	cancel   context.CancelFunc
	cache    string
	redirect string
}

type serviceMicrosoftSetup struct {
	mu    sync.Mutex
	job   *serviceMicrosoftJob
	oauth *serviceMicrosoftOAuthState
	cli   string
	run   func(context.Context, string, ...string) ([]byte, error)
	login func(context.Context, string, string, func(string)) error
	check func(context.Context, servicemail.Config) error
}

func (s *Server) registerServiceMicrosoft(app *fiber.App, rate fiber.Handler) {
	cli, _ := exec.LookPath("az")
	m := &serviceMicrosoftSetup{cli: cli}
	m.run = func(ctx context.Context, cache string, args ...string) ([]byte, error) {
		cmd := microsoftCommand(ctx, cli, cache, args...)
		return cmd.Output()
	}
	m.login = func(ctx context.Context, cache, tenant string, report func(string)) error {
		cmd := microsoftCommand(ctx, cli, cache, "login", "--tenant", tenant, "--use-device-code", "--allow-no-subscriptions", "--output", "json")
		cmd.Stdout = &bytes.Buffer{}
		cmd.Stderr = &microsoftLoginOutput{report: report}
		return cmd.Run()
	}
	m.check = func(ctx context.Context, cfg servicemail.Config) error {
		_, err := (&servicemail.Graph{Config: cfg}).CheckInbox(ctx)
		return err
	}
	s.microsoftSetup = m
	base := "/service_desk/microsoft/setup/"
	app.Get(base, s.authenticate, serviceDeskAdminPermission, s.serviceMicrosoftStatus)
	app.Post(base, s.authenticate, serviceDeskAdminPermission, rate, s.serviceMicrosoftStart)
	app.Post(base+":setup/apply/", s.authenticate, serviceDeskAdminPermission, rate, s.serviceMicrosoftApply)
	app.Post(base+":setup/cancel/", s.authenticate, serviceDeskAdminPermission, s.serviceMicrosoftCancel)
	app.Post("/service_desk/microsoft/oauth/start/", s.authenticate, serviceDeskAdminPermission, rate, s.serviceMicrosoftOAuthStart)
	app.Get(serviceMicrosoftOAuthCallback, rate, s.serviceMicrosoftOAuthCallback)
}

func microsoftCommand(ctx context.Context, cli, cache string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, cli, args...)
	cmd.WaitDelay = 3 * time.Second
	for _, value := range os.Environ() {
		if !strings.HasPrefix(value, "AZURE_CONFIG_DIR=") && !strings.HasPrefix(value, "AZURE_CORE_LOGIN_EXPERIENCE_V2=") && !strings.HasPrefix(value, "AZURE_CORE_COLLECT_TELEMETRY=") {
			cmd.Env = append(cmd.Env, value)
		}
	}
	cmd.Env = append(cmd.Env, "AZURE_CONFIG_DIR="+cache, "AZURE_CORE_LOGIN_EXPERIENCE_V2=off", "AZURE_CORE_COLLECT_TELEMETRY=no")
	return cmd
}

// Only the device code is returned to the browser; CLI output can contain credentials.
type microsoftLoginOutput struct {
	text   string
	report func(string)
}

func (w *microsoftLoginOutput) Write(data []byte) (int, error) {
	w.text += string(data)
	if len(w.text) > 8192 {
		w.text = w.text[len(w.text)-8192:]
	}
	if found := microsoftCode.FindStringSubmatch(w.text); len(found) == 2 {
		w.report(found[1])
	}
	return len(data), nil
}

func (s *Server) serviceMicrosoftStatus(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	m := s.microsoftSetup
	m.mu.Lock()
	defer m.mu.Unlock()
	var view *serviceMicrosoftView
	if m.job != nil && m.job.owner == principal(c).User.ID {
		copy := m.job.view
		view = &copy
	}
	return c.JSON(fiber.Map{"available": m.cli != "" && s.ServiceDesk.Settings != nil, "setup": view})
}

func (s *Server) serviceMicrosoftStart(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	var input struct {
		Mailbox         string `json:"mailbox"`
		Tenant          string `json:"tenant"`
		Origin          string `json:"origin"`
		ExpectedVersion int64  `json:"expected_version"`
	}
	if len(c.Body()) > 2048 || json.Unmarshal(c.Body(), &input) != nil {
		return fiber.ErrBadRequest
	}
	mailbox, err := normalizedServiceEmail(input.Mailbox)
	if err != nil {
		return err
	}
	if input.Tenant == "" {
		input.Tenant = strings.Split(mailbox, "@")[1]
	}
	if !microsoftTenant.MatchString(input.Tenant) {
		return fiber.NewError(400, "Microsoft-Mandant oder verifizierte Domäne prüfen.")
	}
	allowed := false
	for _, origin := range strings.Split(os.Getenv("CORS_ALLOWED_ORIGINS"), ",") {
		if input.Origin == strings.TrimSpace(origin) && strings.HasPrefix(input.Origin, "https://") {
			allowed = true
		}
	}
	if !allowed {
		return fiber.NewError(400, "Die öffentliche Technikeradresse ist nicht freigegeben.")
	}
	m, store := s.microsoftSetup, s.ServiceDesk.Settings
	if m.cli == "" || store == nil {
		return fiber.NewError(503, "Die automatische Einrichtung benötigt Azure CLI auf dem Server und einen konfigurierten Einstellungsspeicher.")
	}
	doc, _, err := store.current()
	if err != nil {
		return fiber.ErrServiceUnavailable
	}
	if input.ExpectedVersion != doc.Version {
		return fiber.NewError(409, "Die Einstellungen wurden geändert. Bitte zuerst neu laden.")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.job != nil && !microsoftFinished(m.job.view.State) {
		return fiber.NewError(409, "Eine Microsoft-Einrichtung läuft bereits. Diese zuerst abschließen oder abbrechen.")
	}
	lock, err := unix.Open(filepath.Join(filepath.Dir(store.path), ".microsoft-setup.lock"), unix.O_CREAT|unix.O_RDWR|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return fiber.ErrServiceUnavailable
	}
	if unix.Flock(lock, unix.LOCK_EX|unix.LOCK_NB) != nil {
		unix.Close(lock)
		return fiber.NewError(409, "Eine andere Serverinstanz richtet Microsoft 365 ein.")
	}
	cache, err := os.MkdirTemp("", "qdt-m365-setup-")
	if err != nil {
		unix.Close(lock)
		return fiber.ErrServiceUnavailable
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	job := &serviceMicrosoftJob{owner: principal(c).User.ID, version: doc.Version, finish: make(chan struct{}, 1), done: make(chan struct{}), cancel: cancel, cache: cache, redirect: input.Origin + "/tickets/settings", view: serviceMicrosoftView{ID: uuid.NewString(), State: "signing_in", Mailbox: mailbox, ExpiresAt: time.Now().Add(10 * time.Minute)}}
	m.job = job
	// shortcut: setup sessions are process-local; after a restart, sign in again and review incomplete Entra apps.
	go s.runMicrosoftSetup(ctx, m, job, input.Tenant, lock)
	return c.Status(202).JSON(job.view)
}

func microsoftFinished(state string) bool {
	return state == "connected" || state == "failed" || state == "cancelled"
}

func (s *Server) serviceMicrosoftApply(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	m := s.microsoftSetup
	m.mu.Lock()
	defer m.mu.Unlock()
	job := m.job
	if job == nil || job.view.ID != c.Params("setup") || job.owner != principal(c).User.ID {
		return fiber.ErrNotFound
	}
	if job.view.State != "consent" {
		return fiber.NewError(409, "Microsoft-Anmeldung und Administratorfreigabe zuerst abschließen.")
	}
	job.view.State = "connecting"
	job.view.Error = ""
	job.finish <- struct{}{}
	return c.Status(202).JSON(job.view)
}

func (s *Server) serviceMicrosoftCancel(c fiber.Ctx) error {
	m := s.microsoftSetup
	m.mu.Lock()
	defer m.mu.Unlock()
	job := m.job
	if job == nil || job.view.ID != c.Params("setup") || job.owner != principal(c).User.ID {
		return fiber.ErrNotFound
	}
	if !microsoftFinished(job.view.State) {
		job.cancel()
	}
	return c.SendStatus(204)
}

func (s *Server) runMicrosoftSetup(ctx context.Context, m *serviceMicrosoftSetup, job *serviceMicrosoftJob, tenant string, lock int) {
	appID := ""
	connected := false
	set := func(state, message string) {
		m.mu.Lock()
		job.view.State, job.view.Error = state, message
		m.mu.Unlock()
	}
	defer func() {
		defer close(job.done)
		job.cancel()
		if appID != "" && !connected {
			cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			_, err := m.run(cleanup, job.cache, "ad", "app", "delete", "--id", appID, "--output", "none")
			cancel()
			if err != nil {
				m.mu.Lock()
				job.view.Error += " Die neue Entra-Anwendung " + appID + " konnte nicht entfernt werden; im Mandanten prüfen."
				m.mu.Unlock()
			}
		}
		os.RemoveAll(job.cache)
		unix.Close(lock)
	}()
	if err := m.login(ctx, job.cache, tenant, func(code string) {
		m.mu.Lock()
		job.view.Code, job.view.LoginURL = code, "https://microsoft.com/devicelogin"
		m.mu.Unlock()
	}); err != nil {
		set("failed", "Microsoft-Anmeldung abgebrochen, abgelaufen oder durch Mandantenrichtlinien blockiert.")
		return
	}
	set("registering", "")
	run := func(args ...string) ([]byte, error) { return m.run(ctx, job.cache, args...) }
	resource := `[{"resourceAppId":"` + microsoftGraphApp + `","resourceAccess":[{"id":"` + microsoftMailRead + `","type":"Role"},{"id":"` + microsoftMailSend + `","type":"Role"}]}]`
	raw, err := run("ad", "app", "create", "--display-name", "QDT RMM Service Desk "+job.view.ID, "--sign-in-audience", "AzureADMyOrg", "--web-redirect-uris", job.redirect, "--required-resource-accesses", resource, "--output", "json")
	var app struct {
		AppID string `json:"appId"`
	}
	if err != nil || json.Unmarshal(raw, &app) != nil || !validMicrosoftID(app.AppID) {
		set("failed", "Die Entra-Anwendung konnte nicht bestätigt werden. Keine automatische Wiederholung; App-Registrierungen im Mandanten prüfen.")
		return
	}
	appID = app.AppID
	m.mu.Lock()
	job.view.AppID = appID
	m.mu.Unlock()
	expires := time.Now().UTC().AddDate(0, 6, 0)
	raw, err = run("ad", "app", "credential", "reset", "--id", appID, "--append", "--display-name", "QDT Service Desk", "--end-date", expires.Format(time.RFC3339), "--output", "json")
	var credential struct{ Password, Tenant string }
	if err != nil || json.Unmarshal(raw, &credential) != nil || credential.Password == "" || !validMicrosoftID(credential.Tenant) {
		set("failed", "Ein Anwendungszugang konnte nicht erstellt werden. Entra-Berechtigungen und Richtlinien prüfen.")
		return
	}
	consent := "https://login.microsoftonline.com/" + credential.Tenant + "/v2.0/adminconsent?" + url.Values{"client_id": {appID}, "scope": {"https://graph.microsoft.com/.default"}, "redirect_uri": {job.redirect}, "state": {job.view.ID}}.Encode()
	m.mu.Lock()
	job.view.TenantID, job.view.ConsentURL, job.view.Code = credential.Tenant, consent, ""
	m.mu.Unlock()
	set("consent", "")
	for {
		select {
		case <-ctx.Done():
			set("cancelled", "Einrichtung abgebrochen oder abgelaufen. Die bisherige Verbindung bleibt erhalten.")
			return
		case <-job.finish:
		}
		cfg := servicemail.Config{TenantID: credential.Tenant, ClientID: appID, ClientSecret: credential.Password, Mailbox: job.view.Mailbox}
		err = microsoftGranted(ctx, m, job)
		if err == nil {
			err = m.check(ctx, cfg)
		}
		if err != nil {
			set("consent", "Freigabe oder Postfachzugriff noch nicht bestätigt. Microsoft-Administratorfreigabe und Postfach prüfen, anschließend erneut prüfen.")
			continue
		}
		m.mu.Lock()
		if ctx.Err() != nil {
			m.mu.Unlock()
			set("cancelled", "Einrichtung abgebrochen oder abgelaufen. Die bisherige Verbindung bleibt erhalten.")
			return
		}
		doc, _, err := s.ServiceDesk.Settings.current()
		if err == nil && doc.Version != job.version {
			err = errors.New("settings changed")
		}
		if err == nil {
			err = s.ServiceDesk.Settings.save(serviceDeskSettingsInput{PortalURL: doc.PortalURL, MailEnabled: false, MailProvider: "microsoft", Mailbox: cfg.Mailbox, Inboxes: []string{}, TenantID: cfg.TenantID, ClientID: cfg.ClientID, ClientSecret: cfg.ClientSecret, SecretExpiresAt: &expires, ExpectedVersion: job.version})
		}
		m.mu.Unlock()
		if err != nil {
			set("failed", "Die Einstellungen wurden zwischenzeitlich geändert oder konnten nicht gespeichert werden. Die bisherige Verbindung bleibt erhalten.")
			return
		}
		connected = true
		set("connected", "")
		return
	}
}

func validMicrosoftID(raw string) bool {
	id, err := uuid.Parse(raw)
	return err == nil && len(raw) == 36 && id != uuid.Nil
}

func microsoftGranted(ctx context.Context, m *serviceMicrosoftSetup, job *serviceMicrosoftJob) error {
	ids := []string{}
	for _, app := range []string{job.view.AppID, microsoftGraphApp} {
		raw, err := m.run(ctx, job.cache, "ad", "sp", "show", "--id", app, "--query", "id", "--output", "tsv")
		id := strings.TrimSpace(string(raw))
		if err != nil || !validMicrosoftID(id) {
			return errors.New("service principal unavailable")
		}
		ids = append(ids, id)
	}
	raw, err := m.run(ctx, job.cache, "rest", "--method", "GET", "--url", "https://graph.microsoft.com/v1.0/servicePrincipals/"+ids[0]+"/appRoleAssignments", "--output", "json")
	var response struct {
		Value []struct {
			ResourceID string `json:"resourceId"`
			AppRoleID  string `json:"appRoleId"`
		}
	}
	if err != nil || json.Unmarshal(raw, &response) != nil {
		return errors.New("consent unavailable")
	}
	read, send := false, false
	for _, role := range response.Value {
		if role.ResourceID == ids[1] {
			read = read || role.AppRoleID == microsoftMailRead
			send = send || role.AppRoleID == microsoftMailSend
		}
	}
	if !read || !send {
		return fmt.Errorf("Microsoft Graph mail permissions missing")
	}
	return nil
}
