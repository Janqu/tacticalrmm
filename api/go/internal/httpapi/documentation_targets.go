package httpapi

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// Public articles (portal_visible) are shown to customers, sites and devices
// listed in these arrays; any match is enough. Internal articles keep their
// targets so a later publication restores them, but no portal reads them.
type articleTargets struct{ Clients, Sites, Agents []int64 }

type articleTargetKind struct {
	name, label string
	limit       int
}

var articleTargetKinds = []articleTargetKind{{"client", "Kunden", 100}, {"site", "Standorte", 200}, {"agent", "Geräte", 500}}

func (t *articleTargets) list(kind string) *[]int64 {
	switch kind {
	case "client":
		return &t.Clients
	case "site":
		return &t.Sites
	default:
		return &t.Agents
	}
}

func (r *serviceRecord) targetFields() []*json.RawMessage {
	return []*json.RawMessage{&r.PortalClientIDs, &r.PortalSiteIDs, &r.PortalAgentIDs}
}

// parseArticleTargets validates the three arrays and rewrites them canonically
// (an omitted or null array becomes []).
func parseArticleTargets(r *serviceRecord) (articleTargets, error) {
	var t articleTargets
	for i, field := range r.targetFields() {
		kind := articleTargetKinds[i]
		ids := []int64{}
		if len(*field) > 0 {
			if err := json.Unmarshal(*field, &ids); err != nil || len(ids) > kind.limit {
				return t, fiber.NewError(400, "Bitte gültige "+kind.label+" für den Artikel auswählen.")
			}
		}
		if ids == nil {
			ids = []int64{}
		}
		seen := map[int64]bool{}
		for _, id := range ids {
			if id < 1 || seen[id] {
				return t, fiber.NewError(400, "Bitte eindeutige "+kind.label+" für den Artikel auswählen.")
			}
			seen[id] = true
		}
		*field, _ = json.Marshal(ids)
		*t.list(kind.name) = ids
	}
	return t, nil
}

func (t articleTargets) empty() bool {
	return len(t.Clients)+len(t.Sites)+len(t.Agents) == 0
}

// articleTargetAllowed is the only authorization for releasing (or revoking) an
// article to a target, used by the editor and the customer view alike.
// A whole customer needs access to every one of its sites; a site needs site
// access; a device needs device listing rights within the caller's scope.
// Targets that no longer exist may always be removed.
func articleTargetAllowed(tx *gorm.DB, c fiber.Ctx, kind string, id int64, removing bool) error {
	table := map[string]string{"client": "clients_client", "site": "clients_site", "agent": "agents_agent"}[kind]
	var exists int64
	if err := tx.Table(table).Where("id=?", id).Count(&exists).Error; err != nil {
		return err
	}
	if exists == 0 {
		if removing {
			return nil
		}
		return fiber.NewError(400, "Das ausgewählte Freigabeziel existiert nicht mehr.")
	}
	switch kind {
	case "client":
		var total, visible int64
		if err := tx.Table("clients_site").Where("client_id=?", id).Count(&total).Error; err != nil {
			return err
		}
		if err := clientSiteScope(tx.Table("clients_site x"), c, false, false).Where("x.client_id=?", id).Count(&visible).Error; err != nil {
			return err
		}
		if total == 0 || visible != total {
			return fiber.NewError(403, "Für eine Freigabe an den ganzen Kunden ist Zugriff auf alle seine Standorte erforderlich.")
		}
	case "site":
		var visible int64
		if err := clientSiteScope(tx.Table("clients_site x"), c, false, false).Where("x.id=?", id).Count(&visible).Error; err != nil {
			return err
		}
		if visible == 0 {
			return fiber.NewError(403, "Mindestens ein ausgewählter Standort ist nicht freigegeben.")
		}
	default:
		if !principal(c).Can("can_list_agents") && !principal(c).Can("can_edit_agent") {
			return errForbidden()
		}
		var visible int64
		if err := agentScope(tx.Table("agents_agent a").Joins("JOIN clients_site s ON s.id=a.site_id"), c).Where("a.id=?", id).Count(&visible).Error; err != nil {
			return err
		}
		if visible == 0 {
			return fiber.NewError(403, "Mindestens ein ausgewähltes Gerät ist nicht freigegeben.")
		}
	}
	return nil
}

// checkArticleTargetChanges authorizes only added and removed targets, so a
// site-scoped editor can save an article whose other releases it cannot see.
func checkArticleTargetChanges(tx *gorm.DB, c fiber.Ctx, before, after articleTargets) error {
	for _, kind := range articleTargetKinds {
		old, next := *before.list(kind.name), *after.list(kind.name)
		for _, id := range next {
			if !slices.Contains(old, id) {
				if err := articleTargetAllowed(tx, c, kind.name, id, false); err != nil {
					return err
				}
			}
		}
		for _, id := range old {
			if !slices.Contains(next, id) {
				if err := articleTargetAllowed(tx, c, kind.name, id, true); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

type portalAgent struct {
	ID       int64  `json:"id"`
	Hostname string `json:"hostname"`
	SiteID   int64  `json:"site_id"`
}

// servicePortalAgents names the device targets of an article for the editor,
// limited to devices the caller may list.
func servicePortalAgents(db *gorm.DB, c fiber.Ctx, r serviceRecord) ([]portalAgent, error) {
	agents := []portalAgent{}
	var ids []int64
	if r.Kind != "articles" || json.Unmarshal(r.PortalAgentIDs, &ids) != nil || len(ids) == 0 || (!principal(c).Can("can_list_agents") && !principal(c).Can("can_edit_agent")) {
		return agents, nil
	}
	err := agentScope(db.Table("agents_agent a").Joins("JOIN clients_site s ON s.id=a.site_id"), c).Where("a.id IN ?", ids).Select("a.id,a.hostname,a.site_id").Order("a.hostname,a.id").Find(&agents).Error
	return agents, err
}

func portalArticleClientID(c fiber.Ctx) (int64, error) {
	id, err := strconv.ParseInt(c.Query("client"), 10, 64)
	if err != nil || id < 1 {
		return 0, fiber.NewError(400, "Bitte einen Kunden auswählen.")
	}
	return id, nil
}

// portalArticleCustomer lists, for one customer, every article released to the
// customer, one of its sites or one of its devices (within the caller's scope),
// read from the same article columns the editor writes.
func (s *Server) portalArticleCustomer(c fiber.Ctx) error {
	clientID, err := portalArticleClientID(c)
	if err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	type site struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	sites := []site{}
	if err := clientSiteScope(db.Table("clients_site x"), c, false, false).Where("x.client_id=?", clientID).Select("x.id,x.name").Order("lower(x.name),x.id").Find(&sites).Error; err != nil {
		return err
	}
	if len(sites) == 0 {
		return fiber.NewError(404, "Not found.")
	}
	siteIDs := make([]int64, len(sites))
	for i, x := range sites {
		siteIDs[i] = x.ID
	}
	var client struct {
		Name            string
		ArticlesEnabled bool
	}
	if err := db.Raw(`SELECT c.name, COALESCE(pc.articles_enabled, true) AS articles_enabled FROM clients_client c LEFT JOIN go_service_portal_client pc ON pc.client_id=c.id WHERE c.id=?`, clientID).Scan(&client).Error; err != nil {
		return err
	}
	rows := []serviceRecord{}
	err = serviceVisible(db, c, "articles").
		Where(`portal_client_ids @> jsonb_build_array(?::bigint)
			OR EXISTS (SELECT 1 FROM jsonb_array_elements_text(portal_site_ids) t(v) WHERE t.v::bigint IN ?)
			OR EXISTS (SELECT 1 FROM jsonb_array_elements_text(portal_agent_ids) t(v) JOIN agents_agent a ON a.id=t.v::bigint WHERE a.site_id IN ?)`, clientID, siteIDs, siteIDs).
		Select("id,site_id,title,category,version,portal_visible,portal_client_ids,portal_site_ids,portal_agent_ids,article_software_name").
		Order("lower(title),id").Limit(501).Find(&rows).Error
	if err != nil {
		return err
	}
	more := len(rows) > 500
	if more {
		rows = rows[:500]
	}
	type device = portalAgent
	type entry struct {
		ID              int64    `json:"id"`
		SiteID          int64    `json:"site_id"`
		Title           string   `json:"title"`
		Category        string   `json:"category"`
		Version         int64    `json:"version"`
		Public          bool     `json:"public"`
		SoftwareName    string   `json:"article_software_name"`
		Client          bool     `json:"client"`
		Sites           []int64  `json:"sites"`
		Devices         []device `json:"devices"`
		agentCandidates []int64
	}
	entries := make([]entry, 0, len(rows))
	var agentIDs []int64
	for i := range rows {
		t, err := parseArticleTargets(&rows[i])
		if err != nil {
			return err
		}
		e := entry{ID: rows[i].ID, SiteID: rows[i].SiteID, Title: rows[i].Title, Category: rows[i].Category, Version: rows[i].Version, Public: rows[i].PortalVisible, SoftwareName: rows[i].ArticleSoftwareName, Client: slices.Contains(t.Clients, clientID), Sites: []int64{}, Devices: []device{}, agentCandidates: t.Agents}
		for _, id := range t.Sites {
			if slices.Contains(siteIDs, id) {
				e.Sites = append(e.Sites, id)
			}
		}
		agentIDs = append(agentIDs, t.Agents...)
		entries = append(entries, e)
	}
	devices := map[int64]device{}
	if len(agentIDs) > 0 {
		found := []device{}
		if err := db.Table("agents_agent").Where("id IN ? AND site_id IN ?", agentIDs, siteIDs).Select("id,hostname,site_id").Find(&found).Error; err != nil {
			return err
		}
		for _, d := range found {
			devices[d.ID] = d
		}
	}
	for i := range entries {
		for _, id := range entries[i].agentCandidates {
			if d, ok := devices[id]; ok {
				entries[i].Devices = append(entries[i].Devices, d)
			}
		}
	}
	manage := principal(c).Can("can_manage_sites") && principal(c).User.AgentID == nil && !principal(c).User.IsInstallerUser &&
		articleTargetAllowed(db, c, "client", clientID, false) == nil
	return c.JSON(fiber.Map{"client": fiber.Map{"id": clientID, "name": client.Name}, "articles_enabled": client.ArticlesEnabled, "can_manage_client": manage,
		"can_list_devices": principal(c).Can("can_list_agents") || principal(c).Can("can_edit_agent"), "sites": sites, "articles": entries, "has_more": more})
}

// portalArticleCustomerSwitch turns the article area of one customer on or off.
func (s *Server) portalArticleCustomerSwitch(c fiber.Ctx) error {
	clientID, err := portalArticleClientID(c)
	if err != nil {
		return err
	}
	var input struct {
		ArticlesEnabled *bool `json:"articles_enabled"`
	}
	if json.Unmarshal(c.Body(), &input) != nil || input.ArticlesEnabled == nil {
		return fiber.NewError(400, "Ungültige Einstellung.")
	}
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		if err := articleTargetAllowed(tx, c, "client", clientID, false); err != nil {
			return err
		}
		if err := tx.Exec(`INSERT INTO go_service_portal_client(client_id,articles_enabled,updated_at) VALUES(?,?,?)
			ON CONFLICT (client_id) DO UPDATE SET articles_enabled=EXCLUDED.articles_enabled, updated_at=EXCLUDED.updated_at`, clientID, *input.ArticlesEnabled, time.Now().UTC()).Error; err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "modify", Message: "Customer portal articles switched", AfterValue: map[string]any{"client_id": clientID, "articles_enabled": *input.ArticlesEnabled}})
	})
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"articles_enabled": *input.ArticlesEnabled})
}

// portalArticleTarget adds or removes one release target of one article. It
// bumps the article version so an editor with a stale copy gets a conflict
// instead of silently restoring the old targets.
func (s *Server) portalArticleTarget(c fiber.Ctx) error {
	var input struct {
		ArticleID int64  `json:"article_id"`
		Kind      string `json:"kind"`
		ID        int64  `json:"id"`
		Released  bool   `json:"released"`
	}
	if json.Unmarshal(c.Body(), &input) != nil || input.ArticleID < 1 || input.ID < 1 || (input.Kind != "client" && input.Kind != "site" && input.Kind != "agent") {
		return fiber.NewError(400, "Ungültige Freigabe.")
	}
	var result serviceRecord
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		r, err := serviceLoadID(tx, c, "articles", input.ArticleID, true)
		if err != nil {
			return err
		}
		t, err := parseArticleTargets(&r)
		if err != nil {
			return err
		}
		list := t.list(input.Kind)
		if slices.Contains(*list, input.ID) == input.Released {
			result = r
			return nil
		}
		if err := articleTargetAllowed(tx, c, input.Kind, input.ID, !input.Released); err != nil {
			return err
		}
		if input.Released {
			*list = append(*list, input.ID)
		} else {
			*list = slices.DeleteFunc(*list, func(id int64) bool { return id == input.ID })
		}
		if r.PortalVisible && t.empty() {
			return fiber.NewError(409, "Der Artikel ist öffentlich und braucht mindestens ein Freigabeziel. Im Editor auf „Intern“ stellen, um ihn ganz zurückzuziehen.")
		}
		for _, k := range articleTargetKinds {
			if k.name == input.Kind && len(*list) > k.limit {
				return fiber.NewError(400, "Zu viele Freigabeziele für diesen Artikel.")
			}
		}
		r.PortalClientIDs, _ = json.Marshal(t.Clients)
		r.PortalSiteIDs, _ = json.Marshal(t.Sites)
		r.PortalAgentIDs, _ = json.Marshal(t.Agents)
		r.Version++
		if err := tx.Table("go_service_record").Where("id=?", r.ID).Updates(map[string]any{"portal_client_ids": string(r.PortalClientIDs), "portal_site_ids": string(r.PortalSiteIDs), "portal_agent_ids": string(r.PortalAgentIDs), "version": r.Version}).Error; err != nil {
			return err
		}
		result = r
		return audit.Write(tx, audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: "modify", Message: "Article release target changed", AfterValue: map[string]any{"id": r.ID, "kind": "articles", "version": r.Version, "target": input.Kind, "target_id": input.ID, "released": input.Released}})
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return fiber.NewError(404, "Not found.")
	}
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"id": result.ID, "version": result.Version, "portal_visible": result.PortalVisible, "portal_client_ids": result.PortalClientIDs, "portal_site_ids": result.PortalSiteIDs, "portal_agent_ids": result.PortalAgentIDs})
}
