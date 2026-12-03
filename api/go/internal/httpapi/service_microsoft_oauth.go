package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"golang.org/x/oauth2"
)

const serviceMicrosoftOAuthCallback = "/service_desk/microsoft/oauth/callback/"

var microsoftErrorCode = regexp.MustCompile(`AADSTS[0-9]{4,9}`)

// Only Microsoft's numeric error code leaves the server; descriptions can contain account data.
func microsoftOAuthFailure(kind, detail string) string {
	if code := microsoftErrorCode.FindString(detail); code != "" {
		return kind + "&code=" + code
	}
	return kind
}

type serviceMicrosoftOAuthState struct {
	state, verifier, origin string
	version                 int64
	expires                 time.Time
}

func serviceMicrosoftOAuthConfig(doc serviceDeskDocument) (*oauth2.Config, error) {
	base, err := url.Parse(strings.TrimRight(os.Getenv("AGENT_API_URL"), "/"))
	if err != nil || base.Scheme != "https" || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" || base.Path != "" || !microsoftTenant.MatchString(doc.TenantID) || !validMicrosoftID(doc.ClientID) || doc.ClientSecret == "" {
		return nil, errors.New("Microsoft OAuth application or public API address is incomplete")
	}
	return &oauth2.Config{
		ClientID: doc.ClientID, ClientSecret: doc.ClientSecret,
		RedirectURL: base.String() + serviceMicrosoftOAuthCallback,
		Scopes:      []string{"offline_access", "User.Read", "Mail.Read", "Mail.Read.Shared", "Mail.Send", "Mail.Send.Shared"},
		Endpoint:    oauth2.Endpoint{AuthURL: "https://login.microsoftonline.com/" + doc.TenantID + "/oauth2/v2.0/authorize", TokenURL: "https://login.microsoftonline.com/" + doc.TenantID + "/oauth2/v2.0/token", AuthStyle: oauth2.AuthStyleInParams},
	}, nil
}

func (s *Server) serviceMicrosoftOAuthStart(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	store := s.ServiceDesk.Settings
	if store == nil {
		return fiber.ErrServiceUnavailable
	}
	var input struct {
		Origin          string `json:"origin"`
		ExpectedVersion int64  `json:"expected_version"`
	}
	if len(c.Body()) > 512 || json.Unmarshal(c.Body(), &input) != nil {
		return fiber.ErrBadRequest
	}
	allowed := false
	for _, origin := range strings.Split(os.Getenv("CORS_ALLOWED_ORIGINS"), ",") {
		if input.Origin == strings.TrimSpace(origin) && strings.HasPrefix(input.Origin, "https://") {
			allowed = true
		}
	}
	if !allowed {
		return fiber.ErrBadRequest
	}
	doc, _, err := store.current()
	if err != nil {
		return fiber.ErrServiceUnavailable
	}
	if doc.Version != input.ExpectedVersion {
		return fiber.NewError(409, "Einstellungen wurden geändert. Bitte neu laden.")
	}
	if doc.MailProvider != "microsoft_oauth" || doc.Mailbox == "" || len(doc.Inboxes) != 0 {
		return fiber.NewError(400, "OAuth-Supportpostfach zuerst speichern; weitere Postfächer sind in diesem Modus nicht eingerichtet.")
	}
	config, err := serviceMicrosoftOAuthConfig(doc)
	if err != nil {
		return fiber.NewError(400, "Microsoft-App und öffentliche API-Adresse prüfen.")
	}
	state := &serviceMicrosoftOAuthState{state: uuid.NewString(), verifier: oauth2.GenerateVerifier(), origin: input.Origin, version: doc.Version, expires: time.Now().Add(10 * time.Minute)}
	s.microsoftSetup.mu.Lock()
	s.microsoftSetup.oauth = state
	s.microsoftSetup.mu.Unlock()
	return c.JSON(fiber.Map{"auth_url": config.AuthCodeURL(state.state, oauth2.S256ChallengeOption(state.verifier), oauth2.SetAuthURLParam("prompt", "select_account")), "callback_url": config.RedirectURL})
}

func (s *Server) serviceMicrosoftOAuthCallback(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	m := s.microsoftSetup
	m.mu.Lock()
	state := m.oauth
	if state == nil || state.state != c.Query("state") || time.Now().After(state.expires) {
		m.mu.Unlock()
		return fiber.ErrBadRequest
	}
	m.oauth = nil
	m.mu.Unlock()
	redirect := state.origin + "/tickets/settings?microsoft_oauth="
	if c.Query("error") != "" || c.Query("code") == "" {
		return c.Redirect().To(redirect + microsoftOAuthFailure("denied", c.Query("error_description")))
	}
	doc, _, err := s.ServiceDesk.Settings.current()
	if err != nil || doc.Version != state.version || doc.MailProvider != "microsoft_oauth" {
		return c.Redirect().To(redirect + "changed")
	}
	config, err := serviceMicrosoftOAuthConfig(doc)
	if err != nil {
		return c.Redirect().To(redirect + "configuration")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	token, err := config.Exchange(ctx, c.Query("code"), oauth2.VerifierOption(state.verifier))
	if err != nil {
		return c.Redirect().To(redirect + microsoftOAuthFailure("exchange", err.Error()))
	}
	if token.RefreshToken == "" {
		return c.Redirect().To(redirect + "exchange")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://graph.microsoft.com/v1.0/users/"+url.PathEscape(doc.Mailbox)+"/mailFolders/inbox?$select=id", nil)
	if err != nil {
		return c.Redirect().To(redirect + "mailbox")
	}
	req.Header.Set("Authorization", "Bearer "+token.AccessToken)
	client := &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return c.Redirect().To(redirect + "mailbox")
	}
	io.Copy(io.Discard, io.LimitReader(res.Body, 1024))
	res.Body.Close()
	if res.StatusCode != 200 {
		return c.Redirect().To(redirect + "mailbox")
	}
	if err := s.ServiceDesk.Settings.connectOAuth(state.version, token.RefreshToken); err != nil {
		return c.Redirect().To(redirect + "changed")
	}
	return c.Redirect().To(redirect + "connected")
}
