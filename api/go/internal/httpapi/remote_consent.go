package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// Einwilligung am Gerät vor einer Fernwartung: global -> Kunde -> Standort -> Gerät, je Feld gilt der
// spezifischste gesetzte Wert. Erzwungen wird sie nur in der nativen Fernsteuerung (Agent zeigt den Dialog,
// der Server gibt Bild und Steuerung erst danach frei); alle anderen Wege sind bei "ask" gesperrt.

const (
	remoteConsentCapability = "remote_consent_v1"
	remoteConsentBlocked    = "Für dieses Gerät ist eine Einwilligung vor der Fernwartung vorgeschrieben. Dieser Weg erzwingt sie nicht; bitte die native Fernsteuerung verwenden."
)

// Wege ohne nachweislich erzwungene Einwilligung; Clients blenden sie bei "ask" aus.
var remoteConsentBlockedMethods = []string{"rustdesk", "vnc", "rdp", "screenshot", "files"}

type remoteConsentValues struct {
	Mode           *string `json:"mode"`
	OnTimeout      *string `json:"on_timeout"`
	OnNoUser       *string `json:"on_no_user"`
	TimeoutSeconds *int    `json:"timeout_seconds"`
}

type remoteConsentRow struct {
	Scope          string
	Mode           *string
	OnTimeout      *string
	OnNoUser       *string
	TimeoutSeconds *int
}

func (r remoteConsentRow) values() remoteConsentValues {
	return remoteConsentValues{r.Mode, r.OnTimeout, r.OnNoUser, r.TimeoutSeconds}
}

type remoteConsent struct {
	Mode           string `json:"mode"`
	OnTimeout      string `json:"on_timeout"`
	OnNoUser       string `json:"on_no_user"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

func (v remoteConsentValues) validate() error {
	for _, field := range []struct {
		name    string
		value   *string
		allowed []string
	}{{"mode", v.Mode, []string{"off", "ask"}}, {"on_timeout", v.OnTimeout, []string{"deny", "allow"}}, {"on_no_user", v.OnNoUser, []string{"deny", "allow"}}} {
		if field.value != nil && !slices.Contains(field.allowed, *field.value) {
			return validationError{field.name: {"Ungültiger Wert."}}
		}
	}
	if v.TimeoutSeconds != nil && (*v.TimeoutSeconds < 10 || *v.TimeoutSeconds > 120) {
		return validationError{"timeout_seconds": {"Zulässig sind 10 bis 120 Sekunden."}}
	}
	return nil
}

// resolveRemoteConsent liefert je Feld den spezifischsten Wert und seine Herkunft ("default" = eingebaut).
func resolveRemoteConsent(rows []remoteConsentRow) (remoteConsent, map[string]string) {
	out := remoteConsent{Mode: "off", OnTimeout: "deny", OnNoUser: "allow", TimeoutSeconds: 30}
	source := map[string]string{"mode": "default", "on_timeout": "default", "on_no_user": "default", "timeout_seconds": "default"}
	for _, scope := range []string{"global", "client", "site", "agent"} {
		for _, row := range rows {
			if row.Scope != scope {
				continue
			}
			if row.Mode != nil {
				out.Mode, source["mode"] = *row.Mode, scope
			}
			if row.OnTimeout != nil {
				out.OnTimeout, source["on_timeout"] = *row.OnTimeout, scope
			}
			if row.OnNoUser != nil {
				out.OnNoUser, source["on_no_user"] = *row.OnNoUser, scope
			}
			if row.TimeoutSeconds != nil {
				out.TimeoutSeconds, source["timeout_seconds"] = *row.TimeoutSeconds, scope
			}
		}
	}
	return out, source
}

// Wirksamer Modus für Listenabfragen mit den Aliasen a (agents_agent) und s (clients_site).
const (
	remoteConsentJoins = `LEFT JOIN qdt_remote_consent ra ON ra.scope='agent' AND ra.scope_id=a.id
 LEFT JOIN qdt_remote_consent rs ON rs.scope='site' AND rs.scope_id=a.site_id
 LEFT JOIN qdt_remote_consent rc ON rc.scope='client' AND rc.scope_id=s.client_id
 LEFT JOIN qdt_remote_consent rg ON rg.scope='global'`
	remoteConsentMode = "COALESCE(ra.mode,rs.mode,rc.mode,rg.mode,'off')"
)

// remoteConsentRows lädt alle gesetzten Ebenen von global bis zum angegebenen Ziel.
func (s *Server) remoteConsentRows(ctx context.Context, scope string, id int64) ([]remoteConsentRow, error) {
	var rows []remoteConsentRow
	err := s.DB.WithContext(ctx).Raw(`SELECT r.scope,r.mode,r.on_timeout,r.on_no_user,r.timeout_seconds FROM qdt_remote_consent r
 WHERE r.scope='global'
 OR (r.scope=@scope AND r.scope_id=@id)
 OR (@scope = 'site' AND r.scope='client' AND r.scope_id=(SELECT client_id FROM clients_site WHERE id=@id))
 OR (@scope = 'agent' AND r.scope='site' AND r.scope_id=(SELECT site_id FROM agents_agent WHERE id=@id))
 OR (@scope = 'agent' AND r.scope='client' AND r.scope_id=(SELECT s.client_id FROM agents_agent a JOIN clients_site s ON s.id=a.site_id WHERE a.id=@id))`,
		map[string]any{"scope": scope, "id": id}).Scan(&rows).Error
	return rows, err
}

func (s *Server) remoteConsentFor(ctx context.Context, agentID string) (remoteConsent, error) {
	var pk int64
	found := s.DB.WithContext(ctx).Table("agents_agent").Select("id").Where("agent_id = ?", agentID).Limit(1).Scan(&pk)
	if found.Error != nil {
		return remoteConsent{}, found.Error
	}
	if found.RowsAffected == 0 {
		return remoteConsent{}, agentNotFound()
	}
	rows, err := s.remoteConsentRows(ctx, "agent", pk)
	if err != nil {
		return remoteConsent{}, err
	}
	policy, _ := resolveRemoteConsent(rows)
	return policy, nil
}

// requireNoRemoteConsent sperrt Wege, die keine Einwilligung erzwingen. Lesefehler sperren ebenfalls.
func (s *Server) requireNoRemoteConsent(ctx context.Context, agentID string) error {
	policy, err := s.remoteConsentFor(ctx, agentID)
	if err != nil {
		return err
	}
	if policy.Mode != "off" {
		return fiber.NewError(409, remoteConsentBlocked)
	}
	return nil
}

// withRemoteConsent ergänzt den Sitzungsvalidator eines Terminal- oder Kommando-WS um die
// Einwilligungssperre: wird sie während der Sitzung verlangt, endet die Sitzung.
func (s *Server) withRemoteConsent(agentID string, validate func(context.Context) error) func(context.Context) error {
	return func(ctx context.Context) error {
		if err := validate(ctx); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		return s.requireNoRemoteConsent(ctx, agentID)
	}
}

func remoteConsentSupported(health any) bool {
	reply, _ := health.(map[string]any)
	rc, _ := reply["remote_control"].(map[string]any)
	capabilities, _ := rc["capabilities"].([]any)
	return slices.Contains(capabilities, any(remoteConsentCapability))
}

func (p remoteConsent) apply(payload map[string]string, requester string) {
	payload["consent"] = p.Mode
	payload["consent_on_timeout"] = p.OnTimeout
	payload["consent_on_no_user"] = p.OnNoUser
	payload["consent_timeout"] = strconv.Itoa(p.TimeoutSeconds)
	payload["consent_requester"] = requester
}

// result ordnet die Agent-Antwort ein; allowed nur, wenn das gemeldete Ergebnis zur Einstellung passt.
func (p remoteConsent) result(reply any) (result string, allowed bool) {
	row, _ := reply.(map[string]any)
	result, _ = row["consent"].(string)
	switch result {
	case "granted":
		return result, true
	case "timeout":
		return result, p.OnTimeout == "allow"
	case "no_user":
		return result, p.OnNoUser == "allow"
	case "denied":
		return result, false
	}
	return "unconfirmed", false
}

func remoteConsentFailure(result string) fiber.Map {
	message := map[string]string{
		"denied":      "Der Benutzer am Gerät hat die Fernwartung abgelehnt.",
		"timeout":     "Der Benutzer am Gerät hat nicht rechtzeitig geantwortet.",
		"no_user":     "Am Gerät ist kein Benutzer angemeldet, der einwilligen könnte.",
		"unsupported": "Für dieses Gerät ist eine Einwilligung vorgeschrieben, der Agent unterstützt die Abfrage aber nicht. Bitte den Agent aktualisieren.",
		"unconfirmed": "Der Agent hat die Einwilligung nicht bestätigt; die Fernwartung wurde nicht gestartet.",
	}[result]
	return fiber.Map{"action": "error", "code": "consent_" + result, "message": message}
}

func remoteConsentGranted(result string) string {
	switch result {
	case "timeout":
		return "Keine Antwort am Gerät; Fernwartung laut Einstellung zugelassen."
	case "no_user":
		return "Kein Benutzer angemeldet; Fernwartung laut Einstellung zugelassen."
	}
	return "Der Benutzer am Gerät hat die Fernwartung zugelassen."
}

// checkRemoteConsent liest die Einstellung für diesen Start und verweigert Agents ohne Abfrage (fail-closed).
func (s *Server) checkRemoteConsent(ctx context.Context, send func(any) error, session remoteSession) (remoteConsent, bool) {
	off := remoteConsent{Mode: "off"}
	if session.consent == nil {
		return off, true
	}
	policy, err := session.consent(ctx)
	if err != nil {
		s.Logger.Error("remote consent lookup failed", "error_type", fmt.Sprintf("%T", err))
		send(fiber.Map{"action": "error", "code": "consent_unavailable", "message": "Die Einwilligungseinstellung konnte nicht gelesen werden; die Fernwartung wird nicht gestartet."})
		return off, false
	}
	if policy.Mode == "off" {
		return policy, true
	}
	check, done := context.WithTimeout(ctx, 5*time.Second)
	defer done()
	// "health" kennt auch der älteste Agent; ein unbekannter RPC bliebe dort ohne Antwort.
	health, err := s.NATS.Request(check, session.agentID, map[string]any{"func": "health"}, 5*time.Second)
	if err != nil {
		send(fiber.Map{"action": "error", "code": "start_unavailable", "message": "Der Agent antwortet nicht; ohne Einwilligungsabfrage wird die Fernwartung nicht gestartet."})
		return policy, false
	}
	if !remoteConsentSupported(health) {
		s.recordRemoteAction(ctx, session, "consent_unsupported", nil)
		send(remoteConsentFailure("unsupported"))
		return policy, false
	}
	return policy, true
}

type remoteConsentTarget struct {
	scope, name string
	id          int64
	agentID     *string
	supported   *bool
}

func (s *Server) registerRemoteConsent(app *fiber.App) {
	app.Get("/core/remote-consent/agents/", s.authenticate, require("can_list_agents"), s.remoteConsentAgents)
	for _, route := range []struct {
		path, read string
		load       func(fiber.Ctx) (remoteConsentTarget, error)
	}{
		{"/core/remote-consent/", "can_view_core_settings", s.remoteConsentGlobal},
		{"/clients/:pk<regex(^[0-9]+$)>/remote-consent/", "can_list_clients", s.remoteConsentOrg(false)},
		{"/clients/sites/:pk<regex(^[0-9]+$)>/remote-consent/", "can_list_sites", s.remoteConsentOrg(true)},
		{"/agents/:agent_id/remote-consent/", "can_list_agents", s.remoteConsentAgent},
	} {
		app.Get(route.path, s.authenticate, require(route.read), s.readRemoteConsent(route.load))
		// Wer nur verbinden oder Geräte bearbeiten darf, soll die Abfrage nicht selbst abschalten können.
		app.Put(route.path, s.authenticate, require("can_edit_core_settings"), s.writeRemoteConsent(route.load))
	}
}

func (s *Server) remoteConsentGlobal(fiber.Ctx) (remoteConsentTarget, error) {
	return remoteConsentTarget{scope: "global", name: "global"}, nil
}

func (s *Server) remoteConsentOrg(site bool) func(fiber.Ctx) (remoteConsentTarget, error) {
	return func(c fiber.Ctx) (remoteConsentTarget, error) {
		id, err := identifier(c)
		if err != nil {
			return remoteConsentTarget{}, err
		}
		db := s.DB.WithContext(c.Context())
		if err := hasPermOnObject(db, c, site, id); err != nil {
			return remoteConsentTarget{}, err
		}
		org, err := loadOrg(db, site, id, false)
		return remoteConsentTarget{scope: objectType(site), id: id, name: org.Name}, err
	}
}

func (s *Server) remoteConsentAgent(c fiber.Ctx) (remoteConsentTarget, error) {
	agent, hostname, err := s.commandAgent(c)
	if err != nil {
		return remoteConsentTarget{}, err
	}
	var row struct {
		ID            int64
		RemoteControl json.RawMessage
	}
	if err := s.DB.WithContext(c.Context()).Table("agents_agent").Select("id,remote_control").Where("agent_id = ?", agent).Take(&row).Error; err != nil {
		return remoteConsentTarget{}, err
	}
	var remote any
	if len(row.RemoteControl) > 0 {
		if err := json.Unmarshal(row.RemoteControl, &remote); err != nil {
			return remoteConsentTarget{}, err
		}
	}
	supported := remoteConsentSupported(map[string]any{"remote_control": remote})
	return remoteConsentTarget{scope: "agent", id: row.ID, name: hostname, agentID: &agent, supported: &supported}, nil
}

// remoteConsentAgents nennt alle sichtbaren Geräte mit wirksamem "ask", damit Listen nicht je Gerät nachfragen.
func (s *Server) remoteConsentAgents(c fiber.Ctx) error {
	ids := []string{}
	err := agentScope(s.DB.WithContext(c.Context()).Table("agents_agent a").Joins("JOIN clients_site s ON s.id=a.site_id").Joins(remoteConsentJoins), c).
		Where(remoteConsentMode+"<>'off'").Order("a.agent_id").Pluck("a.agent_id", &ids).Error
	if err != nil {
		return err
	}
	c.Set("Cache-Control", "no-store")
	return c.JSON(fiber.Map{"agent_ids": ids})
}

func (s *Server) remoteConsentResponse(c fiber.Ctx, target remoteConsentTarget) error {
	rows, err := s.remoteConsentRows(c.Context(), target.scope, target.id)
	if err != nil {
		return err
	}
	effective, source := resolveRemoteConsent(rows)
	own, blocked := remoteConsentValues{}, []string{}
	for _, row := range rows {
		if row.Scope == target.scope {
			own = row.values()
		}
	}
	if effective.Mode != "off" {
		blocked = remoteConsentBlockedMethods
	}
	body := fiber.Map{"scope": target.scope, "own": own, "effective": effective, "source": source, "blocked_methods": blocked,
		"can_edit": principal(c).Can("can_edit_core_settings")}
	if target.supported != nil {
		body["agent_supported"] = *target.supported
	}
	c.Set("Cache-Control", "no-store")
	return c.JSON(body)
}

func (s *Server) readRemoteConsent(load func(fiber.Ctx) (remoteConsentTarget, error)) fiber.Handler {
	return func(c fiber.Ctx) error {
		target, err := load(c)
		if err != nil {
			return err
		}
		return s.remoteConsentResponse(c, target)
	}
}

func (s *Server) writeRemoteConsent(load func(fiber.Ctx) (remoteConsentTarget, error)) fiber.Handler {
	return func(c fiber.Ctx) error {
		target, err := load(c)
		if err != nil {
			return err
		}
		var input remoteConsentValues
		decoder := json.NewDecoder(bytes.NewReader(c.Body()))
		decoder.DisallowUnknownFields()
		if len(c.Body()) > 1024 || decoder.Decode(&input) != nil {
			return fiber.NewError(400, "Ungültige Einwilligungseinstellung")
		}
		if err := input.validate(); err != nil {
			return err
		}
		username := principal(c).User.Username
		err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
			var before []remoteConsentRow
			if err := tx.Raw("SELECT * FROM qdt_remote_consent WHERE scope=? AND scope_id=? FOR UPDATE", target.scope, target.id).Scan(&before).Error; err != nil {
				return err
			}
			entry := audit.Entry{Username: username, Action: "remote_consent_settings", ObjectType: target.scope, AfterValue: input,
				Message: fmt.Sprintf("%s changed the remote consent setting (%s %s)", username, target.scope, target.name)}
			if len(before) > 0 {
				entry.BeforeValue = map[string]any{"mode": before[0].Mode, "on_timeout": before[0].OnTimeout, "on_no_user": before[0].OnNoUser, "timeout_seconds": before[0].TimeoutSeconds}
			}
			if target.agentID != nil {
				entry.Agent, entry.AgentID = &target.name, target.agentID
			}
			if err := audit.Write(tx, entry); err != nil {
				return err
			}
			return tx.Exec(`INSERT INTO qdt_remote_consent(scope,scope_id,mode,on_timeout,on_no_user,timeout_seconds,updated_by,updated_at) VALUES (?,?,?,?,?,?,?,now())
 ON CONFLICT(scope,scope_id) DO UPDATE SET mode=excluded.mode,on_timeout=excluded.on_timeout,on_no_user=excluded.on_no_user,
 timeout_seconds=excluded.timeout_seconds,updated_by=excluded.updated_by,updated_at=excluded.updated_at`,
				target.scope, target.id, input.Mode, input.OnTimeout, input.OnNoUser, input.TimeoutSeconds, username).Error
		})
		if err != nil {
			return err
		}
		return s.remoteConsentResponse(c, target)
	}
}
