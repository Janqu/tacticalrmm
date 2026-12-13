package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// Device groups: customer admins with the device_power flag switch every agent of
// their client that carries a portal-visible tag (see agent_portal_tags.go).
// Locked agents and servers are never switched.

const portalGroupPowerMax = 200

func (s *Server) registerPortalDeviceGroups(app *fiber.App, base string, writeRate fiber.Handler) {
	groups := base + "/device-groups/"
	app.Get(groups, s.portalAuthenticate, portalAdminGuard, s.portalDeviceGroups)
	app.Post(groups+"power/", s.portalAuthenticate, portalAdminGuard, writeRate, s.portalDeviceGroupPower)
}

func portalClientAgents(db *gorm.DB, contact serviceContact) *gorm.DB {
	return db.Table("agents_agent g").Where("g.site_id IN (?)", portalClientSites(db, contact.ClientID))
}

func agentOnline(lastSeen *time.Time, offlineTime int64, now time.Time) bool {
	return agentStatus(&agentListRow{LastSeen: lastSeen, OfflineTime: offlineTime}, now) == "online"
}

type portalDeviceGroup struct {
	Tag    string `json:"tag"`
	Total  int    `json:"total"`
	Online int    `json:"online"`
	Locked int    `json:"locked"`
}

func (s *Server) portalDeviceGroups(c fiber.Ctx) error {
	contact := portalContact(c)
	if !portalDevicePower(contact) {
		return fiber.NewError(403, "Für Geräteaktionen fehlt die Berechtigung. Bitte wenden Sie sich an QDT.")
	}
	var rows []struct {
		Tags        json.RawMessage
		LastSeen    *time.Time
		OfflineTime int64
		Locked      bool
	}
	// Only tags staff marked as visible become groups (go_portal_tag); the rest stay internal.
	err := portalClientAgents(s.DB.WithContext(c.Context()), contact).Where("EXISTS (SELECT 1 FROM unnest(g.tags) t WHERE " + portalTagVisibleSQL + ")").
		Select("to_jsonb(ARRAY(SELECT t FROM unnest(g.tags) t WHERE " + portalTagVisibleSQL + ")) AS tags, g.last_seen, g.offline_time, " + portalPowerLockedSQL + " AS locked").Order("g.id").Find(&rows).Error
	if err != nil {
		return err
	}
	// Tags match case-insensitively, like the staff bulk target; the first spelling wins.
	byKey, now := map[string]*portalDeviceGroup{}, time.Now()
	for _, row := range rows {
		var tags []string
		_ = json.Unmarshal(row.Tags, &tags)
		for _, tag := range tags {
			key := strings.ToLower(tag)
			group := byKey[key]
			if group == nil {
				group = &portalDeviceGroup{Tag: tag}
				byKey[key] = group
			}
			group.Total++
			if agentOnline(row.LastSeen, row.OfflineTime, now) {
				group.Online++
			}
			if row.Locked {
				group.Locked++
			}
		}
	}
	out := make([]portalDeviceGroup, 0, len(byKey))
	for _, group := range byKey {
		out = append(out, *group)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Tag) < strings.ToLower(out[j].Tag) })
	return c.JSON(fiber.Map{"results": out})
}

type portalGroupAgent struct {
	wolAgent
	AgentID     string
	Name        string
	LastSeen    *time.Time
	OfflineTime int64
	Locked      bool
}

// portalGroupTargets splits the tag's agents into eligible ones and skip counts.
// Reboot and shutdown need an online device, wake an offline one.
func portalGroupTargets(db *gorm.DB, contact serviceContact, tag, action string) (eligible []portalGroupAgent, total, locked, state int, err error) {
	var agents []portalGroupAgent
	// The portal never shows hostnames: devices are named after their inventory asset.
	err = portalClientAgents(db, contact).Where("EXISTS (SELECT 1 FROM unnest(g.tags) t WHERE lower(t) = lower(?) AND "+portalTagVisibleSQL+")", tag).
		Select("g.agent_id, g.hostname, COALESCE(g.public_ip,'') AS public_ip, g.site_id, g.wmi_detail, g.last_seen, g.offline_time, " + portalPowerLockedSQL + ` AS locked,
		COALESCE((SELECT a.name FROM qdt_inventory_asset a WHERE a.agent_id=g.id AND a.site_id=g.site_id ORDER BY a.id LIMIT 1), '') AS name`).
		Order("g.id").Find(&agents).Error
	now := time.Now()
	for _, agent := range agents {
		switch {
		case agent.Locked:
			locked++
		case agentOnline(agent.LastSeen, agent.OfflineTime, now) == (action == "wake"):
			state++
		default:
			eligible = append(eligible, agent)
		}
	}
	return eligible, len(agents), locked, state, err
}

func (s *Server) portalDeviceGroupPower(c fiber.Ctx) error {
	contact := portalContact(c)
	if !portalDevicePower(contact) {
		return fiber.NewError(403, "Für Geräteaktionen fehlt die Berechtigung. Bitte wenden Sie sich an QDT.")
	}
	var input struct {
		Tag     string `json:"tag"`
		Action  string `json:"action"`
		Preview bool   `json:"preview"`
	}
	if len(c.Body()) > 1024 || json.Unmarshal(c.Body(), &input) != nil || portalPowerCommands[input.Action].label == "" || strings.TrimSpace(input.Tag) == "" || strings.ContainsRune(input.Tag, 0) {
		return fiber.NewError(400, "Ungültige Aktion.")
	}
	input.Tag = strings.TrimSpace(input.Tag)
	db := s.DB.WithContext(c.Context())
	eligible, total, locked, state, err := portalGroupTargets(db, contact, input.Tag, input.Action)
	if err != nil {
		return err
	}
	if total == 0 {
		return fiber.NewError(404, "Für diese Gruppe sind keine Geräte vorhanden.")
	}
	counts := fiber.Map{"affected": len(eligible), "skipped_locked": locked, "skipped_state": state}
	if input.Preview {
		names := make([]string, len(eligible))
		for i, agent := range eligible {
			names[i] = agent.Name
			if names[i] == "" {
				names[i] = "Gerät ohne Inventareintrag"
			}
		}
		counts["devices"] = names
		return c.JSON(counts)
	}
	if len(eligible) == 0 {
		return fiber.NewError(409, "Kein Gerät dieser Gruppe ist für diese Aktion bereit.")
	}
	if len(eligible) > portalGroupPowerMax {
		return fiber.NewError(400, "Höchstens 200 Geräte pro Gruppenaktion. Bitte wenden Sie sich an QDT.")
	}
	if s.NATS == nil {
		return fiber.NewError(503, "Gerätesteuerung ist derzeit nicht verfügbar.")
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		return auditGroupPower(tx, contact, portalAuditInfo(c, contact), input.Tag, input.Action, eligible, locked, state)
	}); err != nil {
		return err
	}
	go s.dispatchGroupPower(contact.Email, clientIP(c), input.Action, eligible)
	counts["detail"] = portalPowerCommands[input.Action].label + " wurde an " + strconv.Itoa(len(eligible)) + " Gerät(e) gesendet."
	return c.JSON(counts)
}

// auditGroupPower writes one entry per device plus a summary, before anything is sent.
func auditGroupPower(tx *gorm.DB, contact serviceContact, info map[string]any, tag, action string, targets []portalGroupAgent, locked, state int) error {
	ids := make([]string, len(targets))
	for i, agent := range targets {
		ids[i] = agent.AgentID
		debug := maps.Clone(info)
		debug["tag"] = tag
		if err := audit.Write(tx, audit.Entry{Username: contact.Email, Agent: &agent.Hostname, AgentID: &agent.AgentID, ObjectType: "agent", Action: "agent_power",
			AfterValue: map[string]any{"action": action, "tag": tag}, Message: "Customer portal group " + action + " requested by " + contact.Email, DebugInfo: debug}); err != nil {
			return err
		}
	}
	return audit.Write(tx, audit.Entry{Username: contact.Email, ObjectType: "bulk", Action: "bulk_action",
		AfterValue: map[string]any{"action": action, "tag": tag, "agents": ids, "skipped_locked": locked, "skipped_state": state},
		Message:    "Customer portal group " + action + " for tag " + tag + " requested by " + contact.Email, DebugInfo: info})
}

// dispatchGroupPower runs after the response; outcomes go to the WOL audit and the log.
// ponytail: fire-and-forget with 8 parallel sends; persist per-device results if customers need them.
func (s *Server) dispatchGroupPower(actor, ip, action string, targets []portalGroupAgent) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	slots := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for _, agent := range targets {
		wg.Go(func() {
			// A panic here would take down the whole API: log it and let the other devices run.
			defer func() {
				if r := recover(); r != nil && s.Logger != nil {
					s.Logger.Error("portal group power action panicked", "agent_id", agent.AgentID, "action", action, "panic", fmt.Sprint(r))
				}
			}()
			slots <- struct{}{}
			defer func() { <-slots }()
			var err error
			if action == "wake" {
				var result wolResult
				if result, err = s.nativeWOL(ctx, ip, actor, agent.AgentID, agent.wolAgent); err == nil && result.status != 200 {
					err = fiber.NewError(result.status, result.code)
				}
			} else {
				err = s.sendAgentPower(ctx, agent.AgentID, portalPowerCommands[action].command)
			}
			if err != nil && s.Logger != nil {
				s.Logger.Warn("portal group power action failed", "agent_id", agent.AgentID, "action", action, "reason", err.Error())
			}
		})
	}
	wg.Wait()
}
