package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

type rustDeskSettings struct {
	Host             string `json:"host"`
	Relay            string `json:"relay"`
	API              string `json:"api"`
	Key              string `json:"key"`
	URL              string `json:"url"`
	SHA256           string `json:"sha256"`
	MacAMD64URL      string `json:"mac_amd64_url"`
	MacAMD64SHA256   string `json:"mac_amd64_sha256"`
	MacARM64URL      string `json:"mac_arm64_url"`
	MacARM64SHA256   string `json:"mac_arm64_sha256"`
	LinuxAMD64URL    string `json:"linux_amd64_url"`
	LinuxAMD64SHA256 string `json:"linux_amd64_sha256"`
	LinuxARM64URL    string `json:"linux_arm64_url"`
	LinuxARM64SHA256 string `json:"linux_arm64_sha256"`
	// Geräteabgleich und Rollout über den RustDesk-API-Server (rustdesk_sync.go).
	// Der Token ist geheim: nie an Agents senden, in GET-Antworten maskieren.
	APIToken        string  `json:"api_token,omitempty"`
	ClientConfigID  string  `json:"client_config_id,omitempty"`
	RequiredClients []int64 `json:"required_clients,omitempty"`
	RequiredSites   []int64 `json:"required_sites,omitempty"`
	// Setzt beim Verbinden ein befristetes Kennwort am Gerät; ersetzt dessen dauerhaftes Kennwort.
	SessionPassword bool `json:"session_password,omitempty"`
}

func (v rustDeskSettings) validate() error {
	if len(v.APIToken) > 256 || strings.ContainsAny(v.APIToken, "\r\n\x00 ") || (v.ClientConfigID != "" && !rustDeskUUIDPattern.MatchString(v.ClientConfigID)) || len(v.RequiredClients) > 10000 || len(v.RequiredSites) > 10000 {
		return errors.New("Ungültige Einstellungen für den RustDesk-Abgleich")
	}
	for _, s := range []string{v.Host, v.Relay, v.API, v.Key, v.URL} {
		if len(s) > 2048 || strings.ContainsAny(s, "\r\n\x00") {
			return errors.New("Ungültige RustDesk-Konfiguration")
		}
	}
	for _, s := range []string{v.Host, v.Relay} {
		u, e := url.Parse("tcp://" + s)
		if e != nil || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			return errors.New("Server und Relay als Hostname mit optionalem Port eingeben")
		}
	}
	if v.Key == "" {
		return errors.New("Der öffentliche Serverschlüssel fehlt")
	}
	for _, s := range []string{v.API, v.URL} {
		u, e := url.Parse(s)
		if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" {
			return errors.New("API- und Download-Adresse müssen HTTPS ohne Zugangsdaten oder Abfrageparameter verwenden")
		}
	}
	digest, e := hex.DecodeString(v.SHA256)
	if e != nil || len(digest) != 32 {
		return errors.New("SHA-256 muss 64 Hexadezimalzeichen enthalten")
	}

	for _, asset := range [][3]string{{v.MacAMD64URL, v.MacAMD64SHA256, "macOS-Paket eine HTTPS-DMG-Adresse"}, {v.MacARM64URL, v.MacARM64SHA256, "macOS-Paket eine HTTPS-DMG-Adresse"},
		{v.LinuxAMD64URL, v.LinuxAMD64SHA256, "Linux-Paket eine HTTPS-DEB-Adresse"}, {v.LinuxARM64URL, v.LinuxARM64SHA256, "Linux-Paket eine HTTPS-DEB-Adresse"}} {
		if asset[0] == "" && asset[1] == "" {
			continue
		}
		u, err := url.Parse(asset[0])
		hash, hashErr := hex.DecodeString(asset[1])
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || len(asset[0]) > 2048 || hashErr != nil || len(hash) != 32 {
			return errors.New("Für jedes " + asset[2] + " ohne Zugangsdaten und den zugehörigen SHA-256 eintragen")
		}
	}
	return nil
}

func (s *Server) registerRustDesk(app *fiber.App) {
	app.Get("/core/rustdesk/", s.authenticate, require("can_edit_core_settings"), s.rustDeskSettings)
	app.Put("/core/rustdesk/", s.authenticate, require("can_edit_core_settings"), s.rustDeskSettings)
	app.Get("/agents/:agent_id/rustdesk/", s.authenticate, require("can_use_mesh"), s.rustDeskAgent)
	app.Post("/agents/:agent_id/rustdesk/", s.authenticate, require("can_use_mesh"), s.rustDeskAgent)
	s.registerRustDeskSync(app)
}

func (s *Server) rustDeskSettings(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	if c.Method() == "PUT" {
		var config rustDeskSettings
		if len(c.Body()) > 16384 || json.Unmarshal(c.Body(), &config) != nil {
			return fiber.NewError(400, "Ungültige Konfiguration")
		}
		// The shown token is masked; an unchanged masked value keeps the stored one.
		if strings.Contains(config.APIToken, "•") {
			stored, err := s.loadRustDeskSettings(c)
			if err != nil {
				return err
			}
			config.APIToken = stored.APIToken
		}
		if err := config.validate(); err != nil {
			return fiber.NewError(400, err.Error())
		}
		raw, err := json.Marshal(config)
		if err != nil {
			return err
		}
		err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
			if err := audit.Write(tx, audit.Entry{Username: principal(c).User.Username, Action: "rustdesk_settings", ObjectType: "core", Message: "RustDesk server configuration changed"}); err != nil {
				return err
			}
			if err := tx.Exec("INSERT INTO qdt_rustdesk_settings (id,config) VALUES (1,?::jsonb) ON CONFLICT(id) DO UPDATE SET config=excluded.config", string(raw)).Error; err != nil {
				return err
			}
			return nil
		})
		if err != nil {
			return err
		}
		config.APIToken, _ = maskToken(config.APIToken).(string)
		return c.JSON(config)
	}
	config, err := s.loadRustDeskSettings(c)
	if err != nil {
		return err
	}
	config.APIToken, _ = maskToken(config.APIToken).(string)
	return c.JSON(config)
}

func (s *Server) loadRustDeskSettings(c fiber.Ctx) (rustDeskSettings, error) {
	return s.loadRustDeskConfig(c.Context())
}

func (s *Server) loadRustDeskConfig(ctx context.Context) (rustDeskSettings, error) {
	var row struct{ Config json.RawMessage }
	var config rustDeskSettings
	result := s.DB.WithContext(ctx).Table("qdt_rustdesk_settings").Where("id=1").Find(&row)
	if result.Error != nil {
		return config, result.Error
	}
	if len(row.Config) > 0 {
		if err := json.Unmarshal(row.Config, &config); err != nil {
			return config, err
		}
	}
	return config, nil
}

// agentJSON is the configuration without server-side secrets and rollout settings.
func (v rustDeskSettings) agentJSON() (string, error) {
	v.APIToken, v.ClientConfigID, v.RequiredClients, v.RequiredSites, v.SessionPassword = "", "", nil, nil, false
	raw, err := json.Marshal(v)
	return string(raw), err
}

func rustDeskConnectURL(config rustDeskSettings, id, password string) string {
	query := url.Values{"key": {config.Key}}
	if password != "" {
		query.Set("password", password)
	}
	return "rustdesk://" + id + "/r@" + config.Host + "?" + query.Encode()
}

// rustDeskSessionPassword sets a fresh random password on the device; the agent
// replaces it after ten minutes. Returns "" when the setting is off. Callers have
// already checked remote-control permission, agent scope and consent.
func (s *Server) rustDeskSessionPassword(ctx context.Context, config rustDeskSettings, agentID, hostname, username string) (string, error) {
	if !config.SessionPassword {
		return "", nil
	}
	raw, err := config.agentJSON()
	if err != nil || s.NATS == nil {
		return "", errors.New("Sitzungskennwort nicht gesetzt: Agent-Kommunikation nicht verfügbar")
	}
	if err := audit.Write(s.DB.WithContext(ctx), audit.Entry{Username: username, Agent: &hostname, AgentID: &agentID, Action: "rustdesk_password", ObjectType: "agent", Message: "RustDesk session password requested"}); err != nil {
		return "", errors.New("Sitzungskennwort nicht gesetzt: Protokollierung fehlgeschlagen")
	}
	password := rand.Text()
	reply, err := s.NATS.Request(ctx, agentID, map[string]any{"func": "rustdesk", "payload": map[string]string{"action": "password", "config": raw, "password": password}}, 15*time.Second)
	if err != nil {
		return "", errors.New("Sitzungskennwort nicht gesetzt: keine Bestätigung vom Agent")
	}
	if status, err := parseRustDeskHealth(reply); err != nil || status.Busy || status.Error != "" {
		return "", errors.New("Sitzungskennwort nicht gesetzt: Agent-Version prüfen oder Kennwortänderung im RustDesk-Client erlauben")
	}
	return password, nil
}

type rustDeskHealth struct {
	Installed  bool   `json:"installed"`
	Running    bool   `json:"running"`
	Configured bool   `json:"configured"`
	Busy       bool   `json:"busy"`
	ID         string `json:"id"`
	Version    string `json:"version"`
	Error      string `json:"error"`
	// Ergebnis der letzten Aktion (neuere Agents); nur Anzeige, sperrt das Verbinden nicht.
	LastError string `json:"last_error,omitempty"`
}

var rustDeskIDPattern = regexp.MustCompile(`^[0-9]{6,16}$`)

func parseRustDeskHealth(reply any) (rustDeskHealth, error) {
	var status rustDeskHealth
	raw, err := json.Marshal(reply)
	if err != nil || len(raw) > 8192 {
		return status, errors.New("invalid RustDesk reply")
	}
	fields, ok := reply.(map[string]any)
	if !ok {
		return status, errors.New("invalid RustDesk reply")
	}
	for _, key := range []string{"installed", "running", "configured", "busy"} {
		if _, ok := fields[key].(bool); !ok {
			return status, errors.New("invalid RustDesk reply")
		}
	}
	if err = json.Unmarshal(raw, &status); err != nil {
		return status, err
	}
	if (status.ID != "" && !rustDeskIDPattern.MatchString(status.ID)) || len(status.Version) > 128 || len(status.Error) > 2048 || len(status.LastError) > 2048 {
		return status, errors.New("invalid RustDesk reply")
	}
	return status, nil
}

// errRustDeskIDRejected: the status was stored, the reported ID was not linked.
var errRustDeskIDRejected = errors.New("reported RustDesk ID rejected")

// storeRustDeskStatus keeps the known ID unless the agent reports a new one or
// that RustDesk is not installed. A reported ID is the agent's own claim: it is
// never taken from another agent (not even from a hostname guess) and, when the
// RustDesk inventory is at hand (inventory != nil), it must be listed there under
// the agent's hostname. A rejected ID is dropped from the stored status too, so
// the sync cannot pick it up as "reported"; the result is errRustDeskIDRejected.
func (s *Server) storeRustDeskStatus(ctx context.Context, agentID string, status rustDeskHealth, inventory map[string]rustDeskDevice) error {
	absent := !status.Installed && !status.Busy && status.Error == "" && status.LastError == ""
	if absent {
		status.ID = ""
	}
	rejected, reason, holder := "", "", ""
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if status.ID != "" {
			var hostname string
			if err := tx.Raw("SELECT hostname FROM agents_agent WHERE agent_id=?", agentID).Scan(&hostname).Error; err != nil {
				return err
			}
			var holders []string
			if err := tx.Raw("SELECT agent_id FROM qdt_rustdesk_device WHERE rustdesk_id=? AND agent_id<>? FOR UPDATE", status.ID, agentID).Scan(&holders).Error; err != nil {
				return err
			}
			device, listed := inventory[status.ID]
			switch {
			case len(holders) > 0:
				reason, holder = "linked to another agent", holders[0]
			case inventory != nil && (!listed || !strings.EqualFold(strings.TrimSpace(device.Hostname), strings.TrimSpace(hostname))):
				reason = "not listed in the RustDesk inventory under the agent's hostname"
			}
			if reason != "" {
				rejected, status.ID = status.ID, ""
			}
		}
		data, err := json.Marshal(status)
		if err != nil {
			return err
		}
		return tx.Exec(`INSERT INTO qdt_rustdesk_device AS d (agent_id,rustdesk_id,status,match_source,checked_at)
 VALUES (@agent,NULLIF(@id,''),CAST(@status AS jsonb),CASE WHEN @id <> '' THEN 'agent' END,now())
 ON CONFLICT(agent_id) DO UPDATE SET rustdesk_id=CASE WHEN @absent THEN NULL ELSE COALESCE(excluded.rustdesk_id,d.rustdesk_id) END,
 match_source=CASE WHEN @absent THEN NULL ELSE COALESCE(excluded.match_source,d.match_source) END,status=excluded.status,checked_at=excluded.checked_at`,
			map[string]any{"agent": agentID, "id": status.ID, "status": string(data), "absent": absent}).Error
	})
	if err != nil || rejected == "" {
		return err
	}
	if s.Logger != nil {
		s.Logger.Warn("Agent-reported RustDesk ID not linked", "agent_id", agentID, "rustdesk_id", rejected, "reason", reason, "linked_agent_id", holder)
	}
	return errRustDeskIDRejected
}

func (s *Server) rustDeskAgent(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	id, hostname, err := s.commandAgent(c)
	if err != nil {
		return err
	}
	var plat string
	if err = s.DB.WithContext(c.Context()).Table("agents_agent").Where("agent_id=?", id).Select("plat").Scan(&plat).Error; err != nil {
		return err
	}
	if plat != "windows" && plat != "darwin" && plat != "linux" {
		return fiber.NewError(400, "RustDesk-Verwaltung ist für Windows, macOS und Linux verfügbar")
	}
	action := "status"
	if c.Method() == "POST" {
		var body struct {
			Action string `json:"action"`
		}
		if json.Unmarshal(c.Body(), &body) != nil {
			return fiber.NewError(400, "Ungültige Aktion")
		}
		action = body.Action
	}
	p := principal(c)
	consent, err := s.remoteConsentFor(c.Context(), id)
	if err != nil {
		return err
	}
	switch action {
	case "status":
	case "connect":
		if !remoteProxyPermissions(p, "vnc") {
			return errForbidden()
		}
		if consent.Mode != "off" {
			return fiber.NewError(409, remoteConsentBlocked)
		}
	case "install", "update", "uninstall", "configure", "restart":
		if !p.Can("can_send_cmd") || !p.Can("can_edit_agent") {
			return errForbidden()
		}
	default:
		return fiber.NewError(400, "Unbekannte RustDesk-Aktion")
	}
	config, err := s.loadRustDeskSettings(c)
	if err != nil {
		return err
	}
	if config.validate() != nil {
		return fiber.NewError(409, "RustDesk zuerst in den globalen Einstellungen einrichten")
	}
	raw, err := config.agentJSON()
	if err != nil {
		return err
	}
	rpcAction := action
	if action == "connect" {
		rpcAction = "status"
	}
	if action != "status" {
		if err = audit.Write(s.DB.WithContext(c.Context()), audit.Entry{Username: p.User.Username, Agent: &hostname, AgentID: &id, Action: "rustdesk_" + action, ObjectType: "agent", Message: "RustDesk action requested: " + action}); err != nil {
			return err
		}
	}
	if s.NATS == nil {
		return fiber.NewError(503, "Agent-Kommunikation nicht verfügbar")
	}
	reply, err := s.NATS.Request(c.Context(), id, map[string]any{"func": "rustdesk", "payload": map[string]string{"action": rpcAction, "config": raw}}, 20*time.Second)
	if err != nil {
		return fiber.NewError(503, "Keine Bestätigung vom Agent. Erreichbarkeit und Agent-Version prüfen; eine gestartete Aktion kann noch laufen. Status vor erneutem Start aktualisieren.")
	}
	status, err := parseRustDeskHealth(reply)
	if err != nil {
		return fiber.NewError(502, "Ungültige RustDesk-Antwort vom Agent")
	}
	if !status.Busy {
		if s.storeRustDeskStatus(c.Context(), id, status, nil) != nil {
			return fiber.NewError(409, "RustDesk-Gerätezuordnung konnte nicht gespeichert werden. Doppelte ID oder Datenbankfehler prüfen.")
		}
	}
	result := fiber.Map{"status": status, "checked_at": time.Now().UTC().Format(time.RFC3339), "can_manage": p.Can("can_send_cmd") && p.Can("can_edit_agent"), "can_connect": remoteProxyPermissions(p, "vnc")}
	if consent.Mode != "off" {
		// Die ID allein genügt im RustDesk-Client zum Verbinden ohne Einwilligung.
		status.ID = ""
		result["status"], result["can_connect"], result["consent_required"] = status, false, true
	} else if !remoteProxyPermissions(p, "vnc") {
		// Die ID allein genügt zum Verbinden; nur für Nutzer mit Fernsteuerungsrecht.
		status.ID = ""
		result["status"] = status
	}
	if action == "connect" {
		if status.Busy || !status.Running || !status.Configured || status.ID == "" || status.Error != "" {
			return fiber.NewError(409, "RustDesk ist noch nicht verbindungsbereit")
		}
		password, err := s.rustDeskSessionPassword(c.Context(), config, id, hostname, p.User.Username)
		if err != nil {
			// Ohne Kennwort fragt der Client nach; verbinden geht trotzdem.
			result["password_error"] = err.Error()
		}
		result["url"] = rustDeskConnectURL(config, status.ID, password)
	}
	return c.JSON(result)
}
