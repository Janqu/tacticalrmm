package httpapi

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/servicemail"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"golang.org/x/oauth2"
	"golang.org/x/sys/unix"
)

const microsoftGraphApp = "00000003-0000-0000-c000-000000000000"
const microsoftMailRead = "810c84a8-4a9e-49e6-bf7d-12d183f40d01"
const microsoftMailSend = "b633e1c5-b582-4048-a93e-9f11b44c7e96"
const microsoftSetupAppName = "QDT RMM Service Desk"
const serviceMicrosoftSetupCallback = "/service_desk/microsoft/setup/callback/"

var microsoftTenant = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]{0,252}$`)

// Delegated scopes of the QDT setup app. openid only yields the tenant ID of the signed-in admin.
var microsoftSetupScopes = []string{"openid", "https://graph.microsoft.com/Application.ReadWrite.All", "https://graph.microsoft.com/AppRoleAssignment.ReadWrite.All"}

type serviceMicrosoftView struct {
	ID        string    `json:"id"`
	State     string    `json:"state"`
	AuthURL   string    `json:"auth_url,omitempty"`
	AppID     string    `json:"app_id,omitempty"`
	TenantID  string    `json:"tenant_id,omitempty"`
	Mailbox   string    `json:"mailbox"`
	Error     string    `json:"error,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
}

type microsoftCallbackResult struct{ code, failure string }

type serviceMicrosoftJob struct {
	view            serviceMicrosoftView
	owner           int64
	version         int64
	state, verifier string
	origin          string
	callback        chan microsoftCallbackResult
	finish          chan struct{}
	done            chan struct{}
	cancel          context.CancelFunc
}

type serviceMicrosoftSetup struct {
	mu    sync.Mutex
	job   *serviceMicrosoftJob
	oauth *serviceMicrosoftOAuthState
	// Microsoft endpoints; tests point them at local fakes.
	login, graph string
	client       *http.Client
	pause        time.Duration
	check        func(context.Context, servicemail.Config) error
}

func (s *Server) registerServiceMicrosoft(app *fiber.App, rate fiber.Handler) {
	m := &serviceMicrosoftSetup{login: "https://login.microsoftonline.com", graph: "https://graph.microsoft.com", pause: 5 * time.Second,
		client: &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	m.check = func(ctx context.Context, cfg servicemail.Config) error {
		_, err := (&servicemail.Graph{Config: cfg}).CheckInbox(ctx)
		return err
	}
	s.microsoftSetup = m
	base := "/service_desk/microsoft/setup/"
	app.Get(base, s.authenticate, serviceDeskAdminPermission, s.serviceMicrosoftStatus)
	app.Post(base, s.authenticate, serviceDeskAdminPermission, rate, s.serviceMicrosoftStart)
	app.Get(serviceMicrosoftSetupCallback, rate, s.serviceMicrosoftSetupCallback)
	app.Post(base+":setup/apply/", s.authenticate, serviceDeskAdminPermission, rate, s.serviceMicrosoftApply)
	app.Post(base+":setup/cancel/", s.authenticate, serviceDeskAdminPermission, s.serviceMicrosoftCancel)
	app.Post("/service_desk/microsoft/oauth/start/", s.authenticate, serviceDeskAdminPermission, rate, s.serviceMicrosoftOAuthStart)
	app.Get(serviceMicrosoftOAuthCallback, rate, s.serviceMicrosoftOAuthCallback)
}

// microsoftPublicAPI is the public HTTPS API base that Microsoft redirects back to.
func microsoftPublicAPI() (string, error) {
	base, err := url.Parse(strings.TrimRight(os.Getenv("AGENT_API_URL"), "/"))
	if err != nil || base.Scheme != "https" || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" || base.Path != "" {
		return "", errors.New("public API address is incomplete")
	}
	return base.String(), nil
}

func microsoftAllowedOrigin(origin string) bool {
	for _, allowed := range strings.Split(os.Getenv("CORS_ALLOWED_ORIGINS"), ",") {
		if origin == strings.TrimSpace(allowed) && strings.HasPrefix(origin, "https://") {
			return true
		}
	}
	return false
}

// The setup app is QDT-owned and multi-tenant; its credentials come only from the server environment.
func (m *serviceMicrosoftSetup) config(tenant string) (*oauth2.Config, error) {
	id, secret := strings.TrimSpace(os.Getenv("QDT_M365_SETUP_CLIENT_ID")), strings.TrimSpace(os.Getenv("QDT_M365_SETUP_CLIENT_SECRET"))
	base, err := microsoftPublicAPI()
	if err != nil || !validMicrosoftID(id) || secret == "" || !microsoftTenant.MatchString(tenant) {
		return nil, errors.New("Microsoft setup application is not configured")
	}
	return &oauth2.Config{
		ClientID: id, ClientSecret: secret, RedirectURL: base + serviceMicrosoftSetupCallback, Scopes: microsoftSetupScopes,
		Endpoint: oauth2.Endpoint{AuthURL: m.login + "/" + tenant + "/oauth2/v2.0/authorize", TokenURL: m.login + "/" + tenant + "/oauth2/v2.0/token", AuthStyle: oauth2.AuthStyleInParams},
	}, nil
}

func (s *Server) serviceMicrosoftStatus(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	m := s.microsoftSetup
	_, err := m.config("organizations")
	m.mu.Lock()
	defer m.mu.Unlock()
	var view *serviceMicrosoftView
	if m.job != nil && m.job.owner == principal(c).User.ID {
		copy := m.job.view
		view = &copy
	}
	return c.JSON(fiber.Map{"available": err == nil && s.ServiceDesk.Settings != nil, "setup": view})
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
	if !microsoftAllowedOrigin(input.Origin) {
		return fiber.NewError(400, "Die öffentliche Technikeradresse ist nicht freigegeben.")
	}
	m, store := s.microsoftSetup, s.ServiceDesk.Settings
	config, err := m.config(input.Tenant)
	if err != nil || store == nil {
		return fiber.NewError(503, "Die Browser-Einrichtung ist auf diesem Server nicht konfiguriert. Eine vorhandene Anwendung kann manuell verbunden werden.")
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
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	job := &serviceMicrosoftJob{owner: principal(c).User.ID, version: doc.Version, state: oauth2.GenerateVerifier(), verifier: oauth2.GenerateVerifier(), origin: input.Origin,
		callback: make(chan microsoftCallbackResult, 1), finish: make(chan struct{}, 1), done: make(chan struct{}), cancel: cancel,
		view: serviceMicrosoftView{ID: uuid.NewString(), State: "signing_in", Mailbox: mailbox, ExpiresAt: time.Now().Add(10 * time.Minute)}}
	job.view.AuthURL = config.AuthCodeURL(job.state, oauth2.S256ChallengeOption(job.verifier), oauth2.SetAuthURLParam("prompt", "select_account"))
	m.job = job
	// shortcut: setup sessions are process-local; after a restart, start again and review incomplete Entra apps.
	go s.runMicrosoftSetup(ctx, m, job, config, lock)
	return c.Status(202).JSON(job.view)
}

// The callback carries no RMM session; the single-use state ties it to the job of the admin who started it.
func (s *Server) serviceMicrosoftSetupCallback(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	m := s.microsoftSetup
	m.mu.Lock()
	job := m.job
	if job == nil || job.state == "" || job.view.State != "signing_in" || subtle.ConstantTimeCompare([]byte(job.state), []byte(c.Query("state"))) != 1 {
		m.mu.Unlock()
		return fiber.ErrBadRequest
	}
	job.state, job.view.AuthURL, job.view.State = "", "", "registering"
	result := microsoftCallbackResult{code: c.Query("code")}
	if c.Query("error") != "" || result.code == "" {
		result = microsoftCallbackResult{failure: microsoftSetupFailure(c.Query("error"), c.Query("error_description"))}
	}
	job.callback <- result
	origin := job.origin
	m.mu.Unlock()
	return c.Redirect().To(origin + "/tickets/settings?microsoft_setup=1")
}

// Only Microsoft's numeric error code is shown; descriptions can contain account data.
func microsoftSetupFailure(kind, detail string) string {
	code := microsoftErrorCode.FindString(detail)
	var message string
	switch {
	case code == "AADSTS65004" || code == "AADSTS65001":
		message = "Die Zustimmung wurde bei Microsoft abgelehnt oder abgebrochen."
	case code == "AADSTS90094" || code == "AADSTS90095":
		message = "Für die QDT-Einrichtungsanwendung fehlt die Administratorzustimmung. Mit einem Konto anmelden, das zustimmen darf (Globaler Administrator oder Administrator für privilegierte Rollen)."
	case strings.HasPrefix(code, "AADSTS53") || code == "AADSTS50105":
		message = "Die Anmeldung wurde durch eine Richtlinie des Microsoft-Mandanten blockiert, zum Beispiel durch bedingten Zugriff. Entra-Anmeldeprotokolle prüfen oder die Anwendung manuell verbinden."
	case code == "AADSTS700016":
		message = "Die QDT-Einrichtungsanwendung ist bei Microsoft nicht als mandantenübergreifende Anwendung verfügbar. Serverkonfiguration prüfen."
	case code == "AADSTS50020":
		message = "Das angemeldete Konto gehört nicht zum Microsoft-Mandanten des Postfachs."
	case kind == "access_denied" || kind == "consent_required":
		message = "Die Zustimmung wurde bei Microsoft abgelehnt oder abgebrochen."
	default:
		message = "Die Microsoft-Anmeldung ist fehlgeschlagen."
	}
	if code != "" {
		message += " (Microsoft-Fehler " + code + ")"
	}
	return message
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
	if job.view.State != "verify" {
		return fiber.NewError(409, "Die Einrichtung wartet derzeit nicht auf eine erneute Prüfung.")
	}
	job.view.State = "verifying"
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

// microsoftGraph holds the admin's setup token for the lifetime of one setup job only; it is never stored.
type microsoftGraph struct {
	base   string
	client *http.Client
	token  string
	pause  time.Duration
}

func (g *microsoftGraph) call(ctx context.Context, method, path string, in, out any) (int, error) {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, g.base+"/v1.0"+path, body)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+g.token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := g.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode/100 != 2 {
		return res.StatusCode, fmt.Errorf("Microsoft Graph %s answered %d", method, res.StatusCode)
	}
	if out != nil && json.Unmarshal(raw, out) != nil {
		return res.StatusCode, errors.New("unreadable Microsoft Graph response")
	}
	return res.StatusCode, nil
}

// Entra replicates new objects with a delay; only "not there yet" answers are retried.
func (g *microsoftGraph) retry(ctx context.Context, method, path string, in, out any) (int, error) {
	for attempt := 1; ; attempt++ {
		status, err := g.call(ctx, method, path, in, out)
		if err == nil || (status != 400 && status != 404) || attempt == 8 {
			return status, err
		}
		select {
		case <-ctx.Done():
			return status, ctx.Err()
		case <-time.After(g.pause):
		}
	}
}

// The ID token comes directly from Microsoft's token endpoint; only its tenant claim is read.
func microsoftTokenTenant(token *oauth2.Token) string {
	raw, _ := token.Extra("id_token").(string)
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	var claims struct {
		TenantID string `json:"tid"`
	}
	if err != nil || json.Unmarshal(payload, &claims) != nil || !validMicrosoftID(claims.TenantID) {
		return ""
	}
	return claims.TenantID
}

const microsoftAppRoleMissing = "Dem angemeldeten Konto fehlt die Berechtigung, Anwendungen zu registrieren (Anwendungsadministrator, Cloudanwendungsadministrator oder Globaler Administrator)."
const microsoftGrantRoleMissing = "Dem angemeldeten Konto fehlt die Rolle „Administrator für privilegierte Rollen“ oder „Globaler Administrator“. Nur diese Rollen dürfen Microsoft-Graph-Anwendungsberechtigungen erteilen."

func (s *Server) runMicrosoftSetup(ctx context.Context, m *serviceMicrosoftSetup, job *serviceMicrosoftJob, config *oauth2.Config, lock int) {
	var graph *microsoftGraph
	appObject, connected := "", false
	set := func(state, message string) {
		m.mu.Lock()
		job.view.State, job.view.Error = state, message
		m.mu.Unlock()
	}
	fail := func(status int, roleMessage, message string) {
		if status == 401 || status == 403 {
			message = roleMessage
		}
		set("failed", message)
	}
	defer func() {
		defer close(job.done)
		job.cancel()
		if appObject != "" && !connected {
			cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			_, err := graph.call(cleanup, http.MethodDelete, "/applications/"+appObject, nil, nil)
			cancel()
			if err != nil {
				m.mu.Lock()
				job.view.Error += " Die neue Entra-Anwendung " + job.view.AppID + " konnte nicht entfernt werden; im Mandanten prüfen."
				m.mu.Unlock()
			}
		}
		if graph != nil {
			graph.token = ""
		}
		unix.Close(lock)
	}()
	var result microsoftCallbackResult
	select {
	case <-ctx.Done():
		set("cancelled", "Einrichtung abgebrochen oder abgelaufen. Die bisherige Verbindung bleibt erhalten.")
		return
	case result = <-job.callback:
	}
	if result.failure != "" {
		set("failed", result.failure)
		return
	}
	if doc, _, err := s.ServiceDesk.Settings.current(); err != nil || doc.Version != job.version {
		set("failed", "Die Einstellungen wurden während der Anmeldung geändert. Bitte neu laden und erneut starten.")
		return
	}
	token, err := config.Exchange(context.WithValue(ctx, oauth2.HTTPClient, m.client), result.code, oauth2.VerifierOption(job.verifier))
	if err != nil {
		set("failed", microsoftSetupFailure("", err.Error()))
		return
	}
	tenant := microsoftTokenTenant(token)
	if tenant == "" || token.AccessToken == "" {
		set("failed", "Microsoft hat keinen gültigen Mandanten bestätigt.")
		return
	}
	graph = &microsoftGraph{base: m.graph, client: m.client, token: token.AccessToken, pause: m.pause}
	m.mu.Lock()
	job.view.TenantID = tenant
	m.mu.Unlock()

	var existing struct {
		Value []struct {
			AppID string `json:"appId"`
		} `json:"value"`
	}
	status, err := graph.call(ctx, http.MethodGet, "/applications?$filter="+url.PathEscape("displayName eq '"+microsoftSetupAppName+"'")+"&$select=appId", nil, &existing)
	if err != nil {
		fail(status, microsoftAppRoleMissing, "Vorhandene Entra-Anwendungen konnten nicht geprüft werden.")
		return
	}
	if len(existing.Value) > 0 {
		message := "Im Mandanten existiert bereits eine Anwendung „" + microsoftSetupAppName + "“"
		if validMicrosoftID(existing.Value[0].AppID) {
			message += " (App-ID " + existing.Value[0].AppID + ")"
		}
		set("failed", message+". Diese in Microsoft Entra prüfen und löschen oder unten manuell verbinden.")
		return
	}
	var app struct {
		ID    string `json:"id"`
		AppID string `json:"appId"`
	}
	roles := []map[string]string{{"id": microsoftMailRead, "type": "Role"}, {"id": microsoftMailSend, "type": "Role"}}
	status, err = graph.call(ctx, http.MethodPost, "/applications", map[string]any{"displayName": microsoftSetupAppName, "signInAudience": "AzureADMyOrg",
		"requiredResourceAccess": []any{map[string]any{"resourceAppId": microsoftGraphApp, "resourceAccess": roles}}}, &app)
	if validMicrosoftID(app.ID) {
		appObject = app.ID
	}
	if err != nil || appObject == "" || !validMicrosoftID(app.AppID) {
		fail(status, microsoftAppRoleMissing, "Die Entra-Anwendung konnte nicht angelegt werden. App-Registrierungen im Mandanten prüfen.")
		return
	}
	m.mu.Lock()
	job.view.AppID = app.AppID
	m.mu.Unlock()
	expires := time.Now().UTC().AddDate(0, 6, 0)
	var secret struct {
		SecretText string `json:"secretText"`
	}
	status, err = graph.retry(ctx, http.MethodPost, "/applications/"+app.ID+"/addPassword", map[string]any{"passwordCredential": map[string]string{"displayName": "QDT Service Desk", "endDateTime": expires.Format(time.RFC3339)}}, &secret)
	if err != nil || secret.SecretText == "" {
		fail(status, microsoftAppRoleMissing, "Ein Anwendungszugang konnte nicht erstellt werden. Entra-Berechtigungen und Richtlinien prüfen.")
		return
	}
	var appSP, graphSP struct {
		ID string `json:"id"`
	}
	status, err = graph.retry(ctx, http.MethodPost, "/servicePrincipals", map[string]string{"appId": app.AppID}, &appSP)
	if err != nil || !validMicrosoftID(appSP.ID) {
		fail(status, microsoftAppRoleMissing, "Der Dienstprinzipal der neuen Anwendung konnte nicht angelegt werden.")
		return
	}
	status, err = graph.call(ctx, http.MethodGet, "/servicePrincipals(appId='"+microsoftGraphApp+"')?$select=id", nil, &graphSP)
	if err != nil || !validMicrosoftID(graphSP.ID) {
		fail(status, microsoftAppRoleMissing, "Microsoft Graph wurde im Mandanten nicht gefunden.")
		return
	}
	// Assigning the app roles directly is the admin consent for Mail.Read and Mail.Send.
	for _, role := range []string{microsoftMailRead, microsoftMailSend} {
		status, err = graph.retry(ctx, http.MethodPost, "/servicePrincipals/"+graphSP.ID+"/appRoleAssignedTo", map[string]string{"principalId": appSP.ID, "resourceId": graphSP.ID, "appRoleId": role}, nil)
		if err != nil {
			fail(status, microsoftGrantRoleMissing, "Die Berechtigungen Mail.Read und Mail.Send konnten nicht erteilt werden.")
			return
		}
	}
	cfg := servicemail.Config{TenantID: tenant, ClientID: app.AppID, ClientSecret: secret.SecretText, Mailbox: job.view.Mailbox}
	for attempt := 1; ; attempt++ {
		set("verifying", "")
		if m.check(ctx, cfg) == nil {
			break
		}
		// New secrets and role assignments reach Exchange with a delay: retry automatically, then on request.
		var timer <-chan time.Time
		var finish chan struct{}
		if attempt < 12 {
			timer = time.After(m.pause)
		} else {
			set("verify", "Anwendung und Berechtigungen sind angelegt, der Postfachzugriff ist aber noch nicht bestätigt. Microsoft übernimmt neue Berechtigungen teils verzögert. Postfachadresse und Exchange-Zugriffsbeschränkungen prüfen, dann erneut prüfen.")
			finish = job.finish
		}
		select {
		case <-ctx.Done():
			set("cancelled", "Einrichtung abgebrochen oder abgelaufen. Die bisherige Verbindung bleibt erhalten.")
			return
		case <-timer:
		case <-finish:
		}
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
}

func validMicrosoftID(raw string) bool {
	id, err := uuid.Parse(raw)
	return err == nil && len(raw) == 36 && id != uuid.Nil
}
