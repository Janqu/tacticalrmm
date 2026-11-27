package httpapi

import (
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
	Host           string `json:"host"`
	Relay          string `json:"relay"`
	API            string `json:"api"`
	Key            string `json:"key"`
	URL            string `json:"url"`
	SHA256         string `json:"sha256"`
	MacAMD64URL    string `json:"mac_amd64_url"`
	MacAMD64SHA256 string `json:"mac_amd64_sha256"`
	MacARM64URL    string `json:"mac_arm64_url"`
	MacARM64SHA256 string `json:"mac_arm64_sha256"`
}

func (v rustDeskSettings) validate() error {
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

	for _, asset := range [][2]string{{v.MacAMD64URL, v.MacAMD64SHA256}, {v.MacARM64URL, v.MacARM64SHA256}} {
		if asset[0] == "" && asset[1] == "" {
			continue
		}
		u, err := url.Parse(asset[0])
		hash, hashErr := hex.DecodeString(asset[1])
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || len(asset[0]) > 2048 || hashErr != nil || len(hash) != 32 {
			return errors.New("Für jedes macOS-Paket eine HTTPS-DMG-Adresse ohne Zugangsdaten und den zugehörigen SHA-256 eintragen")
		}
	}
	return nil
}

func (s *Server) registerRustDesk(app *fiber.App) {
	app.Get("/core/rustdesk/", s.authenticate, require("can_edit_core_settings"), s.rustDeskSettings)
	app.Put("/core/rustdesk/", s.authenticate, require("can_edit_core_settings"), s.rustDeskSettings)
	app.Get("/agents/:agent_id/rustdesk/", s.authenticate, require("can_use_mesh"), s.rustDeskAgent)
	app.Post("/agents/:agent_id/rustdesk/", s.authenticate, require("can_use_mesh"), s.rustDeskAgent)
}

func (s *Server) rustDeskSettings(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	if c.Method() == "PUT" {
		var config rustDeskSettings
		if len(c.Body()) > 16384 || json.Unmarshal(c.Body(), &config) != nil {
			return fiber.NewError(400, "Ungültige Konfiguration")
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
		return c.JSON(config)
	}
	config, err := s.loadRustDeskSettings(c)
	if err != nil {
		return err
	}
	return c.JSON(config)
}

func (s *Server) loadRustDeskSettings(c fiber.Ctx) (rustDeskSettings, error) {
	var row struct{ Config json.RawMessage }
	var config rustDeskSettings
	result := s.DB.WithContext(c.Context()).Table("qdt_rustdesk_settings").Where("id=1").Find(&row)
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

type rustDeskHealth struct {
	Installed  bool   `json:"installed"`
	Running    bool   `json:"running"`
	Configured bool   `json:"configured"`
	Busy       bool   `json:"busy"`
	ID         string `json:"id"`
	Version    string `json:"version"`
	Error      string `json:"error"`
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
	if (status.ID != "" && !rustDeskIDPattern.MatchString(status.ID)) || len(status.Version) > 128 || len(status.Error) > 2048 {
		return status, errors.New("invalid RustDesk reply")
	}
	return status, nil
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
	if plat != "windows" && plat != "darwin" {
		return fiber.NewError(400, "RustDesk-Verwaltung ist für Windows und macOS verfügbar")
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
	switch action {
	case "status":
	case "connect":
		if !remoteProxyPermissions(p, "vnc") {
			return errForbidden()
		}
	case "install", "configure", "restart":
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
	raw, err := json.Marshal(config)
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
	reply, err := s.NATS.Request(c.Context(), id, map[string]any{"func": "rustdesk", "payload": map[string]string{"action": rpcAction, "config": string(raw)}}, 20*time.Second)
	if err != nil {
		return fiber.NewError(503, "Keine Bestätigung vom Agent. Erreichbarkeit und Agent-Version prüfen; eine gestartete Aktion kann noch laufen. Status vor erneutem Start aktualisieren.")
	}
	status, err := parseRustDeskHealth(reply)
	if err != nil {
		return fiber.NewError(502, "Ungültige RustDesk-Antwort vom Agent")
	}
	if !status.Busy {
		data, err := json.Marshal(status)
		if err != nil {
			return err
		}
		result := s.DB.WithContext(c.Context()).Exec(`INSERT INTO qdt_rustdesk_device(agent_id,rustdesk_id,status,checked_at) VALUES (?,NULLIF(?,''),?::jsonb,now())
   ON CONFLICT(agent_id) DO UPDATE SET rustdesk_id=COALESCE(excluded.rustdesk_id,qdt_rustdesk_device.rustdesk_id),status=excluded.status,checked_at=excluded.checked_at`, id, status.ID, string(data))
		if result.Error != nil {
			return fiber.NewError(409, "RustDesk-Gerätezuordnung konnte nicht gespeichert werden. Doppelte ID oder Datenbankfehler prüfen.")
		}
	}
	result := fiber.Map{"status": status, "checked_at": time.Now().UTC().Format(time.RFC3339), "can_manage": p.Can("can_send_cmd") && p.Can("can_edit_agent"), "can_connect": remoteProxyPermissions(p, "vnc")}
	if action == "connect" {
		if status.Busy || !status.Running || !status.Configured || status.ID == "" || status.Error != "" {
			return fiber.NewError(409, "RustDesk ist noch nicht verbindungsbereit")
		}
		result["url"] = "rustdesk://" + status.ID + "/r@" + config.Host + "?" + url.Values{"key": {config.Key}}.Encode()
	}
	return c.JSON(result)
}
