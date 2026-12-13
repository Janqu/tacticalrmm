package httpapi

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The Wazuh connector (deploy/wazuh/qdt-rmm-connector.py) runs on the manager
// and talks only outbound: every sync carries new alerts, the agent inventory
// and results of earlier commands, and the reply hands out queued commands.

const (
	wazuhStream       = "wazuh"
	wazuhMaxAlerts    = 1000
	wazuhMaxAgents    = 20000
	wazuhResendAfter  = 5 * time.Minute
	wazuhCommandBatch = 50
)

var (
	wazuhIDPattern    = regexp.MustCompile(`^[0-9]{3,6}$`)
	wazuhGroupPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)
	wazuhVersionText  = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+$`)
	wazuhHostPattern  = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
	wazuhOps          = map[string]bool{"assign_group": true, "remove_group": true, "restart": true, "upgrade": true, "delete": true}
)

func (s *Server) registerWazuh(app *fiber.App) {
	app.Post("/wazuh/connector/sync/", s.wazuhConnectorSync)
	app.Get("/wazuh/", s.authenticate, s.wazuhOverview)
	app.Get("/wazuh/agents/", s.authenticate, s.wazuhAgents)
	app.Put("/wazuh/agents/:wid<regex(^[0-9]{3,6}$)>/", s.authenticate, s.wazuhMapAgent)
	app.Get("/wazuh/agents/:wid<regex(^[0-9]{3,6}$)>/commands/", s.authenticate, s.wazuhCommands)
	app.Post("/wazuh/agents/:wid<regex(^[0-9]{3,6}$)>/commands/", s.authenticate, s.wazuhQueueCommand)
	app.Put("/wazuh/settings/", s.authenticate, s.wazuhSettings)
	app.Post("/wazuh/connector/token/", s.authenticate, s.wazuhRotateToken)
}

func wazuhAdmin(p *accounts.Principal) bool {
	return p != nil && p.User.AgentID == nil && !p.User.IsInstallerUser && (p.User.IsSuperuser || (p.Role != nil && p.Role.IsSuperuser))
}

func wazuhViewer(p *accounts.Principal) bool {
	return p != nil && p.User.AgentID == nil && !p.User.IsInstallerUser && p.Can("can_list_alerts")
}

func wazuhDigest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// ---------------------------------------------------------------- connector

type wazuhSyncInput struct {
	ConnectorVersion string            `json:"connector_version"`
	Manager          wazuhManagerInfo  `json:"manager"`
	Agents           *[]wazuhAgentInfo `json:"agents"`
	Groups           *[]wazuhGroupInfo `json:"groups"`
	Alerts           []json.RawMessage `json:"alerts"`
	Acks             []wazuhAck        `json:"acks"`
}

type wazuhManagerInfo struct {
	Name             string `json:"name"`
	Version          string `json:"version"`
	RegistrationHost string `json:"registration_host"`
}

type wazuhAgentInfo struct {
	ID            string     `json:"id"`
	Name          string     `json:"name"`
	IP            string     `json:"ip"`
	Status        string     `json:"status"`
	Version       string     `json:"version"`
	OS            string     `json:"os"`
	Groups        []string   `json:"groups"`
	LastKeepalive *time.Time `json:"last_keepalive"`
	RegisteredAt  *time.Time `json:"registered_at"`
}

type wazuhGroupInfo struct {
	Name   string `json:"name"`
	Agents int    `json:"agents"`
}

type wazuhAck struct {
	ID     int64  `json:"id"`
	OK     bool   `json:"ok"`
	Result string `json:"result"`
}

type wazuhCommand struct {
	ID      int64  `json:"id"`
	Op      string `json:"op"`
	WazuhID string `json:"agent"`
	Arg     string `json:"arg"`
}

func (s *Server) wazuhConnectorSync(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	fields := strings.Fields(c.Get("Authorization"))
	if len(fields) != 2 || fields[0] != "Bearer" || len(fields[1]) < 32 || len(fields[1]) > 128 {
		return fiber.NewError(401, "Invalid connector token.")
	}
	var in wazuhSyncInput
	if err := json.Unmarshal(c.Body(), &in); err != nil {
		return fiber.NewError(400, "Invalid sync payload.")
	}
	if len(in.Alerts) > wazuhMaxAlerts || (in.Agents != nil && len(*in.Agents) > wazuhMaxAgents) || len(in.Acks) > wazuhCommandBatch*4 {
		return fiber.NewError(413, "Sync batch too large.")
	}
	if in.Manager.Version != "" && !wazuhVersionText.MatchString(in.Manager.Version) {
		return fiber.NewError(400, "Invalid manager version.")
	}
	if in.Manager.RegistrationHost != "" && !wazuhHostPattern.MatchString(in.Manager.RegistrationHost) {
		return fiber.NewError(400, "Invalid registration host.")
	}
	var digest string
	if err := s.DB.WithContext(c.Context()).Raw("SELECT token_digest FROM qdt_wazuh_connector WHERE id=1").Scan(&digest).Error; err != nil {
		return err
	}
	if digest == "" || subtle.ConstantTimeCompare([]byte(digest), []byte(wazuhDigest(fields[1]))) != 1 {
		return fiber.NewError(401, "Invalid connector token.")
	}
	agents, err := wazuhCleanAgents(in.Agents)
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	var reply struct {
		MinLevel int            `json:"min_level"`
		Commands []wazuhCommand `json:"commands"`
		Accepted int            `json:"accepted"`
		Unmapped int            `json:"unmapped"`
	}
	reply.Commands = []wazuhCommand{}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var conn struct {
			TokenDigest string
			MinLevel    int
		}
		if err := tx.Raw("SELECT token_digest, min_level FROM qdt_wazuh_connector WHERE id=1 FOR UPDATE").Scan(&conn).Error; err != nil {
			return err
		}
		if subtle.ConstantTimeCompare([]byte(conn.TokenDigest), []byte(wazuhDigest(fields[1]))) != 1 {
			return fiber.NewError(401, "Invalid connector token.")
		}
		reply.MinLevel = conn.MinLevel
		if agents != nil {
			if err := wazuhStoreAgents(tx, agents, now); err != nil {
				return err
			}
		}
		if in.Groups != nil {
			if err := wazuhStoreGroups(tx, *in.Groups); err != nil {
				return err
			}
		}
		for _, ack := range in.Acks {
			if err := tx.Table("qdt_wazuh_command").Where("id=? AND done_at IS NULL AND sent_at IS NOT NULL", ack.ID).
				Updates(map[string]any{"done_at": now, "ok": ack.OK, "result": siemDisplay(ack.Result, 1000)}).Error; err != nil {
				return err
			}
		}
		accepted, unmapped, err := wazuhStoreAlerts(tx, in.Alerts, conn.MinLevel)
		if err != nil {
			return err
		}
		reply.Accepted, reply.Unmapped = accepted, unmapped
		if err := tx.Raw(`UPDATE qdt_wazuh_command SET sent_at=? WHERE id IN (
 SELECT id FROM qdt_wazuh_command WHERE done_at IS NULL AND (sent_at IS NULL OR sent_at<?) ORDER BY id LIMIT ? FOR UPDATE SKIP LOCKED)
 RETURNING id, op, wazuh_id, arg`, now, now.Add(-wazuhResendAfter), wazuhCommandBatch).Scan(&reply.Commands).Error; err != nil {
			return err
		}
		update := map[string]any{
			"last_sync": now, "connector_version": siemDisplay(in.ConnectorVersion, 40),
			"alerts_received": gorm.Expr("alerts_received+?", accepted), "alerts_unmapped": gorm.Expr("alerts_unmapped+?", unmapped),
		}
		if in.Manager.Version != "" {
			update["manager_version"] = strings.TrimPrefix(in.Manager.Version, "v")
			if err := wazuhKeystore(tx, "wazuh_version", strings.TrimPrefix(in.Manager.Version, "v")); err != nil {
				return err
			}
		}
		if in.Manager.Name != "" {
			update["manager_name"] = siemDisplay(in.Manager.Name, 255)
		}
		if in.Manager.RegistrationHost != "" {
			// Write-once: a stolen connector token must not redirect enrolments.
			if err := wazuhKeystoreCreate(tx, "wazuh_manager", in.Manager.RegistrationHost); err != nil {
				return err
			}
		}
		return tx.Table("qdt_wazuh_connector").Where("id=1").Updates(update).Error
	})
	if err != nil {
		return err
	}
	return c.JSON(reply)
}

func wazuhCleanAgents(in *[]wazuhAgentInfo) ([]wazuhAgentInfo, error) {
	if in == nil {
		return nil, nil
	}
	out := make([]wazuhAgentInfo, 0, len(*in))
	seen := map[string]bool{}
	for _, a := range *in {
		if !wazuhIDPattern.MatchString(a.ID) || seen[a.ID] || strings.TrimSpace(a.Name) == "" {
			return nil, fiber.NewError(400, "Invalid Wazuh agent in inventory.")
		}
		seen[a.ID] = true
		groups := []string{}
		for _, g := range a.Groups {
			if wazuhGroupPattern.MatchString(g) {
				groups = append(groups, g)
			}
		}
		a.Name, a.IP, a.Status = siemDisplay(a.Name, 255), siemDisplay(a.IP, 64), siemDisplay(a.Status, 32)
		a.Version, a.OS, a.Groups = siemDisplay(a.Version, 64), siemDisplay(a.OS, 255), groups
		out = append(out, a)
	}
	if !seen["000"] {
		// A real inventory always lists the manager; anything else would wipe mappings.
		return nil, fiber.NewError(400, "Inventory without the manager (000) rejected.")
	}
	return out, nil
}

func wazuhStoreAgents(tx *gorm.DB, agents []wazuhAgentInfo, now time.Time) error {
	ids := make([]string, 0, len(agents))
	for _, a := range agents {
		ids = append(ids, a.ID)
		row := map[string]any{
			"wazuh_id": a.ID, "name": a.Name, "ip": a.IP, "status": a.Status, "version": a.Version, "os": a.OS,
			"groups": "{" + strings.Join(a.Groups, ",") + "}", "last_keepalive": a.LastKeepalive, "registered_at": a.RegisteredAt, "seen_at": now,
		}
		if err := tx.Table("qdt_wazuh_agent").Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "wazuh_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"name", "ip", "status", "version", "os", "groups", "last_keepalive", "registered_at", "seen_at"}),
		}).Create(row).Error; err != nil {
			return err
		}
	}
	if len(ids) == 0 {
		if err := tx.Exec("DELETE FROM qdt_wazuh_agent").Error; err != nil {
			return err
		}
	} else if err := tx.Exec("DELETE FROM qdt_wazuh_agent WHERE wazuh_id NOT IN ?", ids).Error; err != nil {
		return err
	}
	// Automatic mapping: the short hostname must name exactly one RMM agent.
	// ponytail: hostname only; duplicates across clients stay unmapped until an
	// alert label (qdt.agent_id, set by the RMM installer) or an admin maps them.
	if err := tx.Exec("UPDATE qdt_wazuh_agent SET agent_id=NULL, mapped_by='' WHERE mapped_by='hostname'").Error; err != nil {
		return err
	}
	return tx.Exec(`UPDATE qdt_wazuh_agent w SET agent_id=m.id, mapped_by='hostname'
 FROM (SELECT lower(split_part(hostname,'.',1)) AS h, min(id) AS id, count(*) AS n FROM agents_agent GROUP BY 1) m
 WHERE w.mapped_by='' AND w.wazuh_id<>'000' AND m.n=1 AND m.h=lower(split_part(w.name,'.',1))`).Error
}

func wazuhStoreGroups(tx *gorm.DB, groups []wazuhGroupInfo) error {
	if err := tx.Exec("DELETE FROM qdt_wazuh_group").Error; err != nil {
		return err
	}
	rows := []map[string]any{}
	for _, g := range groups {
		if wazuhGroupPattern.MatchString(g.Name) && len(rows) < 1000 {
			rows = append(rows, map[string]any{"name": g.Name, "agents": max(g.Agents, 0)})
		}
	}
	if len(rows) == 0 {
		return nil
	}
	return tx.Table("qdt_wazuh_group").Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error
}

// wazuhKeystore keeps install-script inputs ({{global.wazuh_version}},
// {{global.wazuh_manager}}) in step with the manager.
func wazuhKeystore(tx *gorm.DB, name, value string) error {
	now := time.Now()
	result := tx.Table("core_globalkvstore").Where("name=? AND value<>?", name, value).
		Updates(map[string]any{"value": value, "modified_by": "wazuh-connector", "modified_time": now})
	if result.Error != nil || result.RowsAffected > 0 {
		return result.Error
	}
	return wazuhKeystoreCreate(tx, name, value)
}

func wazuhKeystoreCreate(tx *gorm.DB, name, value string) error {
	now := time.Now()
	var count int64
	if err := tx.Table("core_globalkvstore").Where("name=?", name).Count(&count).Error; err != nil || count > 0 {
		return err
	}
	return tx.Table("core_globalkvstore").Create(map[string]any{
		"name": name, "value": value, "created_by": "wazuh-connector", "created_time": now, "modified_by": "wazuh-connector", "modified_time": now,
	}).Error
}

type wazuhAlert struct {
	ID        string `json:"id"`
	Timestamp string `json:"timestamp"`
	Rule      struct {
		ID          string   `json:"id"`
		Level       int      `json:"level"`
		Description string   `json:"description"`
		Groups      []string `json:"groups"`
		Mitre       struct {
			ID []string `json:"id"`
		} `json:"mitre"`
	} `json:"rule"`
	Agent struct {
		ID     string         `json:"id"`
		Labels map[string]any `json:"labels"`
	} `json:"agent"`
	Data    map[string]any `json:"data"`
	FullLog string         `json:"full_log"`
}

type wazuhTarget struct {
	ID, SiteID int64
	Manual     bool
}

func wazuhStoreAlerts(tx *gorm.DB, raw []json.RawMessage, minLevel int) (int, int, error) {
	if len(raw) == 0 {
		return 0, 0, nil
	}
	targets := map[string]*wazuhTarget{}
	lookup := func(id string) (*wazuhTarget, error) {
		if t, ok := targets[id]; ok {
			return t, nil
		}
		var rows []struct {
			ID, SiteID int64
			MappedBy   string
		}
		err := tx.Raw(`SELECT a.id, a.site_id, w.mapped_by FROM qdt_wazuh_agent w JOIN agents_agent a ON a.id=w.agent_id WHERE w.wazuh_id=?`, id).Scan(&rows).Error
		if err != nil {
			return nil, err
		}
		var t *wazuhTarget
		if len(rows) == 1 {
			t = &wazuhTarget{rows[0].ID, rows[0].SiteID, rows[0].MappedBy == "manual"}
		}
		targets[id] = t
		return t, nil
	}
	accepted, unmapped := 0, 0
	rows := []map[string]any{}
	for _, item := range raw {
		var a wazuhAlert
		if json.Unmarshal(item, &a) != nil || a.ID == "" || len(a.ID) > 64 || !wazuhIDPattern.MatchString(a.Agent.ID) {
			continue
		}
		if a.Rule.Level < minLevel || a.Agent.ID == "000" {
			continue
		}
		target, err := lookup(a.Agent.ID)
		if err != nil {
			return 0, 0, err
		}
		if label := wazuhLabel(a.Agent.Labels); label != "" && (target == nil || !target.Manual) {
			if target, err = wazuhMapByLabel(tx, a.Agent.ID, label); err != nil {
				return 0, 0, err
			}
			targets[a.Agent.ID] = target
		}
		if target == nil {
			unmapped++
			continue
		}
		rows = append(rows, wazuhAlertRow(a, target))
		accepted++
	}
	if len(rows) == 0 {
		return accepted, unmapped, nil
	}
	err := tx.Table("go_siem_alert").Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "agent_id"}, {Name: "stream_id"}, {Name: "sequence"}},
		DoNothing: true,
	}).Create(&rows).Error
	return accepted, unmapped, err
}

// Labels arrive nested ({"qdt":{"agent_id":"…"}}) or flat ({"qdt.agent_id":"…"}).
func wazuhLabel(labels map[string]any) string {
	value, _ := labels["qdt.agent_id"].(string)
	if nested, ok := labels["qdt"].(map[string]any); ok && value == "" {
		value, _ = nested["agent_id"].(string)
	}
	if len(value) == 0 || len(value) > 200 || strings.ContainsAny(value, "\x00 \t\r\n") {
		return ""
	}
	return value
}

func wazuhMapByLabel(tx *gorm.DB, wazuhID, rmmAgentID string) (*wazuhTarget, error) {
	var rows []struct{ ID, SiteID int64 }
	if err := tx.Raw("SELECT id, site_id FROM agents_agent WHERE agent_id=? LIMIT 2", rmmAgentID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) != 1 {
		return nil, nil
	}
	result := tx.Exec("UPDATE qdt_wazuh_agent SET agent_id=?, mapped_by='label' WHERE wazuh_id=? AND mapped_by<>'manual'", rows[0].ID, wazuhID)
	if result.Error != nil || result.RowsAffected != 1 {
		return nil, result.Error
	}
	return &wazuhTarget{ID: rows[0].ID, SiteID: rows[0].SiteID}, nil
}

func wazuhAlertRow(a wazuhAlert, target *wazuhTarget) map[string]any {
	when, err := time.Parse("2006-01-02T15:04:05.999-0700", a.Timestamp)
	if err != nil || when.Year() < 1970 || when.Year() > 9999 {
		when = time.Now()
	}
	h := fnv.New64a()
	h.Write([]byte(a.ID))
	sequence := int64(h.Sum64() & uint64(siemMaxSequence))
	if sequence == 0 {
		sequence = 1
	}
	severity := "low"
	if a.Rule.Level >= 12 {
		severity = "high"
	} else if a.Rule.Level >= 7 {
		severity = "medium"
	}
	vector := "wazuh_rule"
	if rule, err := strconv.Atoi(a.Rule.ID); err == nil && rule >= 0 {
		vector = fmt.Sprintf("wazuh_rule_%d", rule)
	}
	detail := fmt.Sprintf("%s (Level %d)", a.Rule.Description, a.Rule.Level)
	if len(a.Rule.Mitre.ID) > 0 {
		detail += " · MITRE " + strings.Join(a.Rule.Mitre.ID, ", ")
	}
	if len(a.Rule.Groups) > 0 {
		detail += " · " + strings.Join(a.Rule.Groups, ", ")
	}
	if a.FullLog != "" {
		detail += " — " + a.FullLog
	}
	src, _ := siemIP(wazuhData(a.Data, "srcip"), "")
	dst, _ := siemIP(wazuhData(a.Data, "dstip"), "")
	protocol := strings.ToLower(wazuhData(a.Data, "protocol"))
	if !siemLabel.MatchString(protocol) {
		protocol = ""
	}
	process := wazuhData(a.Data, "win", "eventdata", "image")
	if process == "" {
		process = wazuhData(a.Data, "win", "system", "providerName")
	}
	return map[string]any{
		"agent_id": target.ID, "site_id": target.SiteID, "stream_id": wazuhStream, "sequence": sequence,
		"time": when.UTC(), "source": "wazuh", "kind": "wazuh_alert", "vector": vector, "severity": severity,
		"stage": "", "direction": "", "source_ip": src, "source_port": wazuhPort(wazuhData(a.Data, "srcport")),
		"destination_ip": dst, "destination_port": wazuhPort(wazuhData(a.Data, "dstport")), "protocol": protocol,
		"process": siemDisplay(process, 255), "detail": siemDisplay(detail, 1000),
		"event_id": wazuhPort(wazuhData(a.Data, "win", "system", "eventID")),
	}
}

func wazuhData(data map[string]any, path ...string) string {
	var current any = data
	for _, key := range path {
		next, ok := current.(map[string]any)
		if !ok {
			return ""
		}
		current = next[key]
	}
	switch v := current.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

func wazuhPort(value string) int {
	n, err := strconv.Atoi(value)
	if err != nil || n < 0 || n > 65535 {
		return 0
	}
	return n
}

// ---------------------------------------------------------------- dashboard

type wazuhAgentRow struct {
	WazuhID       string     `json:"wazuh_id"`
	Name          string     `json:"name"`
	IP            string     `json:"ip"`
	Status        string     `json:"status"`
	Version       string     `json:"version"`
	OS            string     `json:"os"`
	Groups        string     `json:"-"`
	GroupList     []string   `json:"groups" gorm:"-"`
	LastKeepalive *time.Time `json:"last_keepalive"`
	RegisteredAt  *time.Time `json:"registered_at"`
	MappedBy      string     `json:"mapped_by"`
	AgentID       *string    `json:"agent_id"`
	Hostname      *string    `json:"hostname"`
	Plat          *string    `json:"plat"`
	Site          *string    `json:"site"`
	Client        *string    `json:"client"`
	Outdated      bool       `json:"outdated" gorm:"-"`
	Duplicate     bool       `json:"duplicate" gorm:"-"`
	Pending       int64      `json:"pending_commands"`
}

type wazuhMissingRow struct {
	AgentID  string `json:"agent_id"`
	Hostname string `json:"hostname"`
	Plat     string `json:"plat"`
	Site     string `json:"site"`
	Client   string `json:"client"`
}

func (s *Server) wazuhOverview(c fiber.Ctx) error {
	p := principal(c)
	if !wazuhViewer(p) {
		return errForbidden()
	}
	c.Set("Cache-Control", "no-store")
	db := s.DB.WithContext(c.Context())
	var conn struct {
		Configured       bool       `json:"configured"`
		MinLevel         int        `json:"min_level"`
		ManagerName      string     `json:"manager_name"`
		ManagerVersion   string     `json:"manager_version"`
		ConnectorVersion string     `json:"connector_version"`
		LastSync         *time.Time `json:"last_sync"`
		AlertsReceived   int64      `json:"alerts_received"`
		AlertsUnmapped   int64      `json:"alerts_unmapped"`
	}
	if err := db.Raw(`SELECT token_digest<>'' AS configured, min_level, manager_name, manager_version, connector_version,
 last_sync, alerts_received, alerts_unmapped FROM qdt_wazuh_connector WHERE id=1`).Scan(&conn).Error; err != nil {
		return err
	}
	groups := []wazuhGroupInfo{}
	if err := db.Table("qdt_wazuh_group").Select("name, agents").Order("name").Scan(&groups).Error; err != nil {
		return err
	}
	type scriptRef struct {
		ID       int64    `json:"id"`
		Name     string   `json:"name"`
		Shell    string   `json:"shell"`
		Platform []string `json:"platforms" gorm:"-"`
		Args     []string `json:"args" gorm:"-"`
		Env      []string `json:"env_vars" gorm:"-"`
		Raw      string   `json:"-" gorm:"column:supported_platforms"`
		RawArgs  string   `json:"-" gorm:"column:default_args"`
		RawEnv   string   `json:"-" gorm:"column:env_vars"`
	}
	scripts := []scriptRef{}
	if err := db.Raw(`SELECT id, name, shell, array_to_json(supported_platforms)::text AS supported_platforms,
 array_to_json(args)::text AS default_args, array_to_json(env_vars)::text AS env_vars
 FROM scripts_script WHERE name LIKE 'QDT: Wazuh-Agent %' ORDER BY name`).Scan(&scripts).Error; err != nil {
		return err
	}
	for i := range scripts {
		_ = json.Unmarshal([]byte(scripts[i].Raw), &scripts[i].Platform)
		_ = json.Unmarshal([]byte(scripts[i].RawArgs), &scripts[i].Args)
		_ = json.Unmarshal([]byte(scripts[i].RawEnv), &scripts[i].Env)
	}
	var password int64
	if err := db.Table("core_globalkvstore").Where("name='wazuh_registration_password' AND value<>''").Count(&password).Error; err != nil {
		return err
	}
	return c.JSON(fiber.Map{
		"connector": conn, "groups": groups, "scripts": scripts, "registration_password": password > 0,
		"can_manage": p.Can("can_manage_alerts"), "can_install": p.Can("can_run_scripts"), "is_admin": wazuhAdmin(p),
	})
}

func (s *Server) wazuhAgents(c fiber.Ctx) error {
	p := principal(c)
	if !wazuhViewer(p) {
		return errForbidden()
	}
	c.Set("Cache-Control", "no-store")
	db := s.DB.WithContext(c.Context())
	var managerVersion string
	if err := db.Raw("SELECT manager_version FROM qdt_wazuh_connector WHERE id=1").Scan(&managerVersion).Error; err != nil {
		return err
	}
	join := "JOIN"
	if wazuhAdmin(p) && c.Query("agent_id") == "" {
		join = "LEFT JOIN"
	}
	query := db.Table("qdt_wazuh_agent w").
		Joins(join + " agents_agent a ON a.id=w.agent_id").
		Joins("LEFT JOIN clients_site s ON s.id=a.site_id LEFT JOIN clients_client cl ON cl.id=s.client_id").
		Select(`w.wazuh_id, w.name, w.ip, w.status, w.version, w.os, array_to_json(w.groups)::text AS groups, w.last_keepalive,
 w.registered_at, w.mapped_by, a.agent_id, a.hostname, a.plat, s.name AS site, cl.name AS client,
 (SELECT count(*) FROM qdt_wazuh_command q WHERE q.wazuh_id=w.wazuh_id AND q.done_at IS NULL) AS pending`)
	missing := db.Table("agents_agent a").
		Joins("JOIN clients_site s ON s.id=a.site_id JOIN clients_client cl ON cl.id=s.client_id").
		Where("a.plat IN ? AND NOT EXISTS (SELECT 1 FROM qdt_wazuh_agent w WHERE w.agent_id=a.id)", []string{"windows", "linux", "darwin"}).
		Select("a.agent_id, a.hostname, a.plat, s.name AS site, cl.name AS client")
	if join == "JOIN" {
		query = agentScope(query, c)
	}
	missing = agentScope(missing, c)
	if agent := c.Query("agent_id"); agent != "" {
		if err := s.hasPermOnAgent(c, agent); err != nil {
			return err
		}
		query = query.Where("a.agent_id=?", agent)
		missing = missing.Where("a.agent_id=?", agent)
	}
	rows := []wazuhAgentRow{}
	if err := query.Order("cl.name NULLS FIRST, s.name, w.name").Scan(&rows).Error; err != nil {
		return err
	}
	missingRows := []wazuhMissingRow{}
	if err := missing.Order("cl.name, s.name, a.hostname").Scan(&missingRows).Error; err != nil {
		return err
	}
	perAgent := map[string]int{}
	for _, r := range rows {
		if r.AgentID != nil {
			perAgent[*r.AgentID]++
		}
	}
	for i := range rows {
		r := &rows[i]
		_ = json.Unmarshal([]byte(r.Groups), &r.GroupList)
		if r.GroupList == nil {
			r.GroupList = []string{}
		}
		r.Outdated = managerVersion != "" && r.WazuhID != "000" && strings.TrimPrefix(strings.TrimPrefix(r.Version, "Wazuh "), "v") != managerVersion
		r.Duplicate = r.AgentID != nil && perAgent[*r.AgentID] > 1
	}
	return c.JSON(fiber.Map{"manager_version": managerVersion, "agents": rows, "missing": missingRows})
}

// wazuhAgentAccess loads a Wazuh agent and checks that the caller may act on
// it: mapped agents follow the RMM agent's scope, unmapped ones need an admin.
func (s *Server) wazuhAgentAccess(c fiber.Ctx, wid string) (*string, error) {
	var rows []struct{ AgentID *string }
	err := s.DB.WithContext(c.Context()).Raw(`SELECT a.agent_id FROM qdt_wazuh_agent w LEFT JOIN agents_agent a ON a.id=w.agent_id
 WHERE w.wazuh_id=?`, wid).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	if len(rows) != 1 {
		return nil, fiber.NewError(404, "Wazuh agent not found.")
	}
	if rows[0].AgentID == nil {
		if !wazuhAdmin(principal(c)) {
			return nil, fiber.NewError(404, "Wazuh agent not found.")
		}
		return nil, nil
	}
	return rows[0].AgentID, s.hasPermOnAgent(c, *rows[0].AgentID)
}

func (s *Server) wazuhCommands(c fiber.Ctx) error {
	if !wazuhViewer(principal(c)) {
		return errForbidden()
	}
	if _, err := s.wazuhAgentAccess(c, c.Params("wid")); err != nil {
		return err
	}
	type row struct {
		ID        int64      `json:"id"`
		Op        string     `json:"op"`
		Arg       string     `json:"arg"`
		CreatedBy string     `json:"created_by"`
		CreatedAt time.Time  `json:"created_at"`
		SentAt    *time.Time `json:"sent_at"`
		DoneAt    *time.Time `json:"done_at"`
		OK        *bool      `json:"ok"`
		Result    string     `json:"result"`
	}
	rows := []row{}
	err := s.DB.WithContext(c.Context()).Table("qdt_wazuh_command").Where("wazuh_id=?", c.Params("wid")).
		Order("id DESC").Limit(20).Scan(&rows).Error
	if err != nil {
		return err
	}
	return c.JSON(rows)
}

func (s *Server) wazuhQueueCommand(c fiber.Ctx) error {
	p := principal(c)
	if !wazuhViewer(p) || !p.Can("can_manage_alerts") {
		return errForbidden()
	}
	wid := c.Params("wid")
	var in struct {
		Op    string `json:"op"`
		Group string `json:"group"`
	}
	if err := json.Unmarshal(c.Body(), &in); err != nil || !wazuhOps[in.Op] {
		return fiber.NewError(400, "Unknown Wazuh command.")
	}
	if wid == "000" {
		return fiber.NewError(400, "The Wazuh manager itself cannot be changed here.")
	}
	if (in.Op == "assign_group" || in.Op == "remove_group") != (in.Group != "") || (in.Group != "" && !wazuhGroupPattern.MatchString(in.Group)) {
		return fiber.NewError(400, "A valid Wazuh group is required for group changes only.")
	}
	if in.Op == "delete" && !wazuhAdmin(p) {
		return errForbidden()
	}
	rmmAgent, err := s.wazuhAgentAccess(c, wid)
	if err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	var id int64
	err = db.Transaction(func(tx *gorm.DB) error {
		existing := tx.Raw("SELECT id FROM qdt_wazuh_command WHERE wazuh_id=? AND op=? AND arg=? AND done_at IS NULL LIMIT 1", wid, in.Op, in.Group).Scan(&id)
		if existing.Error != nil || existing.RowsAffected == 1 {
			return existing.Error
		}
		if err := tx.Raw("INSERT INTO qdt_wazuh_command(op, wazuh_id, arg, created_by) VALUES (?,?,?,?) RETURNING id",
			in.Op, wid, in.Group, p.User.Username).Scan(&id).Error; err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: p.User.Username, AgentID: rmmAgent, ObjectType: "wazuh_agent", Action: "execution",
			Message: fmt.Sprintf("Wazuh command %s queued for agent %s", in.Op, wid), AfterValue: map[string]any{"wazuh_id": wid, "op": in.Op, "group": in.Group}})
	})
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"id": id})
}

func (s *Server) wazuhMapAgent(c fiber.Ctx) error {
	p := principal(c)
	if !wazuhAdmin(p) {
		return errForbidden()
	}
	wid := c.Params("wid")
	var in struct {
		AgentID *string `json:"agent_id"`
		Auto    bool    `json:"auto"`
	}
	if err := json.Unmarshal(c.Body(), &in); err != nil {
		return fiber.NewError(400, "Invalid mapping.")
	}
	db := s.DB.WithContext(c.Context())
	return db.Transaction(func(tx *gorm.DB) error {
		update := map[string]any{"agent_id": nil, "mapped_by": "manual"}
		if in.Auto {
			update["mapped_by"] = ""
		} else if in.AgentID != nil {
			var pk []int64
			if err := tx.Table("agents_agent").Where("agent_id=?", *in.AgentID).Limit(2).Pluck("id", &pk).Error; err != nil {
				return err
			}
			if len(pk) != 1 {
				return fiber.NewError(400, "Unknown RMM agent.")
			}
			update["agent_id"] = pk[0]
		}
		result := tx.Table("qdt_wazuh_agent").Where("wazuh_id=? AND wazuh_id<>'000'", wid).Updates(update)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return fiber.NewError(404, "Wazuh agent not found.")
		}
		if err := audit.Write(tx, audit.Entry{Username: p.User.Username, AgentID: in.AgentID, ObjectType: "wazuh_agent", Action: "modify",
			Message: "Wazuh agent " + wid + " mapping changed", AfterValue: map[string]any{"wazuh_id": wid, "agent_id": in.AgentID, "auto": in.Auto}}); err != nil {
			return err
		}
		return c.JSON(fiber.Map{"ok": true})
	})
}

func (s *Server) wazuhSettings(c fiber.Ctx) error {
	p := principal(c)
	if !wazuhAdmin(p) {
		return errForbidden()
	}
	var in struct {
		MinLevel int `json:"min_level"`
	}
	if err := json.Unmarshal(c.Body(), &in); err != nil || in.MinLevel < 3 || in.MinLevel > 15 {
		return fiber.NewError(400, "A level from 3 to 15 is required.")
	}
	return s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Table("qdt_wazuh_connector").Where("id=1").Update("min_level", in.MinLevel).Error; err != nil {
			return err
		}
		if err := audit.Write(tx, audit.Entry{Username: p.User.Username, ObjectType: "wazuh_connector", Action: "modify",
			Message: "Wazuh minimum alert level changed", AfterValue: map[string]any{"min_level": in.MinLevel}}); err != nil {
			return err
		}
		return c.JSON(fiber.Map{"min_level": in.MinLevel})
	})
}

func (s *Server) wazuhRotateToken(c fiber.Ctx) error {
	p := principal(c)
	if !wazuhAdmin(p) {
		return errForbidden()
	}
	c.Set("Cache-Control", "no-store")
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return err
	}
	token := hex.EncodeToString(secret)
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		result := tx.Table("qdt_wazuh_connector").Where("id=1").Update("token_digest", wazuhDigest(token))
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("wazuh connector row missing")
		}
		return audit.Write(tx, audit.Entry{Username: p.User.Username, ObjectType: "wazuh_connector", Action: "modify", Message: "Wazuh connector token rotated"})
	})
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"token": token})
}
