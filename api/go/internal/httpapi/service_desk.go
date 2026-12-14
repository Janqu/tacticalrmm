package httpapi

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/Janqu/qdt-rmm-go/internal/servicemail"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type serviceRecord struct {
	ID                  int64           `json:"id" gorm:"primaryKey"`
	Kind                string          `json:"kind"`
	IncomingChannel     string          `json:"incoming_channel,omitempty" gorm:"-"`
	SiteID              int64           `json:"site_id"`
	AgentID             *int64          `json:"agent_id"`
	Title               string          `json:"title"`
	Body                string          `json:"body"`
	BodyFormat          string          `json:"body_format" gorm:"default:markdown"`
	BodyText            string          `json:"-"`
	Excerpt             string          `json:"excerpt,omitempty" gorm:"->;-:migration"`
	Status              string          `json:"status"`
	Priority            string          `json:"priority"`
	Category            string          `json:"category"`
	Version             int64           `json:"version"`
	Author              string          `json:"author"`
	CreatedAt           time.Time       `json:"created_at"`
	UpdatedAt           time.Time       `json:"updated_at"`
	ExpectedVersion     int64           `json:"expected_version" gorm:"-"`
	TemplatePublic      bool            `json:"template_public"`
	OwnerID             *int64          `json:"owner_id"`
	PortalVisible       bool            `json:"portal_visible"`
	PortalClientIDs     json.RawMessage `json:"portal_client_ids" gorm:"type:jsonb;default:'[]'"`
	PortalSiteIDs       json.RawMessage `json:"portal_site_ids" gorm:"type:jsonb;default:'[]'"`
	PortalAgentIDs      json.RawMessage `json:"portal_agent_ids" gorm:"type:jsonb;default:'[]'"`
	ArticleSoftwareName string          `json:"article_software_name"`
	RequesterID         *int64          `json:"requester_id"`
	PortalClientID      *int64          `json:"-"`
	AssigneeID          *int64          `json:"assignee_id"`
	AssigneeName        string          `json:"assignee_name" gorm:"->;-:migration"`
	AssigneeDisplayName string          `json:"assignee_display_name" gorm:"->;-:migration"`
	Team                string          `json:"team"`
	TicketType          string          `json:"ticket_type" gorm:"default:question"`
	Tags                json.RawMessage `json:"tags" gorm:"type:jsonb;default:'[]'"`
	DueAt               *time.Time      `json:"due_at"`
	FirstResponseAt     *time.Time      `json:"first_response_at" gorm:"->;-:migration"`
	ResponseDueAt       *time.Time      `json:"response_due_at" gorm:"->;-:migration"`
	ResolutionDueAt     *time.Time      `json:"resolution_due_at" gorm:"->;-:migration"`
	SLAPausedAt         *time.Time      `json:"sla_paused_at" gorm:"column:sla_paused_at;->;-:migration"`
	SLAPausedSeconds    int             `json:"-" gorm:"column:sla_paused_seconds;->;-:migration"`
	SLA                 *serviceSLA     `json:"sla" gorm:"-"`
	MergedIntoID        *int64          `json:"merged_into_id" gorm:"->;-:migration"`
	ArticleDraft        bool            `json:"article_draft"`
	ArticlePosition     int             `json:"article_position" gorm:"->;-:migration"`
	// Set only by the mail import (see migration 136): pass, fail, unknown or approved.
	SenderVerification string  `json:"sender_verification,omitempty" gorm:"->;-:migration"`
	mediaRefs          []int64 // media embedded in the body (validateArticleContent)
}
type serviceComment struct {
	Minutes   int       `json:"minutes,omitempty"`
	Source    string    `json:"source,omitempty" gorm:"default:staff"`
	ID        int64     `json:"id" gorm:"primaryKey"`
	RecordID  int64     `json:"record_id"`
	Body      string    `json:"body"`
	Author    string    `json:"author"`
	CreatedAt time.Time `json:"created_at"`
	Public    bool      `json:"public"`
	// Staff detail only: "Vorname Nachname" of a technician author (empty for contacts).
	AuthorDisplayName string `json:"author_display_name,omitempty" gorm:"-"`
	// Avatar lookups: the staff user or portal contact behind Author, if any.
	AuthorUserID    *int64 `json:"author_user_id,omitempty" gorm:"->"`
	AuthorContactID *int64 `json:"author_contact_id,omitempty" gorm:"->"`
	// Set only by the mail import (see migration 136): pass, fail, unknown or approved.
	SenderVerification string `json:"sender_verification,omitempty" gorm:"->;-:migration"`
}

const commentAuthorUserID = "(SELECT id FROM accounts_user WHERE username=go_service_comment.author AND go_service_comment.source='staff' LIMIT 1) AS author_user_id"

func serviceReadPermission(c fiber.Ctx) error {
	if principal(c).User.AgentID != nil {
		return errForbidden()
	}
	return inventoryReadPermission(c)
}
func (s *Server) registerServiceDesk(app *fiber.App) {
	s.passwordExchange = &servicePasswordExchange{}
	s.registerServiceWhatsApp(app)
	s.registerServiceProviders(app)
	s.registerServicePortal(app)
	s.registerDeviceMessages(app)
	s.registerServiceMail(app)
	s.registerServiceLinks(app)
	s.registerServiceWatch(app)
	s.registerServiceCollab(app)
	s.registerServiceTeam(app)
	s.registerServiceMacros(app)
	s.registerServiceBulk(app)
	s.registerServiceRecurrences(app)
	s.registerServiceReports(app)
	s.registerServiceTicketPlus(app)
	s.registerServiceTicketAI(app)
	s.registerDocumentationMedia(app)
	app.Put("/service_desk/:kind/order/", s.authenticate, serviceRecordWritePermission, s.articleOrder)
	base := "/service_desk/:kind/"
	app.Get("/service_desk/saved-views/", s.authenticate, ticketReadPermission, s.serviceSavedViews)
	app.Put("/service_desk/saved-views/", s.authenticate, ticketReadPermission, s.serviceSavedViews)
	passwordPath := base + ":pk<regex(^[0-9]+$)>/password-exchange/"
	staffPassword := func(c fiber.Ctx) error { return s.servicePassword(c, false) }
	app.Get(passwordPath, s.authenticate, serviceRecordReadPermission, staffPassword)
	app.Post(passwordPath+":action/", s.authenticate, serviceRecordReadPermission, staffPassword)
	app.Get("/service_desk/context/", s.authenticate, ticketReadPermission, s.serviceContext)
	app.Get("/service_desk/options/", s.authenticate, ticketReadPermission, s.inventoryOptions)
	app.Get("/service_desk/devices/", s.authenticate, ticketReadPermission, s.serviceDevices)
	app.Get("/service_desk/assignees/", s.authenticate, ticketWritePermission, s.serviceAssignees)
	app.Get("/service_desk/sla/", s.authenticate, serviceDeskAdminPermission, s.serviceSLAPolicies)
	app.Put("/service_desk/sla/", s.authenticate, serviceDeskAdminPermission, s.serviceSLAPolicies)
	app.Get("/service_desk/assignment-rules/", s.authenticate, serviceDeskAdminPermission, s.serviceAssignmentRules)
	app.Put("/service_desk/assignment-rules/", s.authenticate, serviceDeskAdminPermission, s.serviceAssignmentRules)
	app.Post("/service_desk/assignment-rules/test/", s.authenticate, serviceDeskAdminPermission, s.serviceAssignmentTest)
	app.Post("/service_desk/articles/preview/", s.authenticate, serviceReadPermission, s.serviceArticlePreview)
	app.Get("/service_desk/portal-articles/", s.authenticate, serviceReadPermission, s.portalArticleCustomer)
	app.Put("/service_desk/portal-articles/", s.authenticate, inventoryWritePermission, s.portalArticleCustomerSwitch)
	app.Post("/service_desk/portal-articles/targets/", s.authenticate, inventoryWritePermission, s.portalArticleTarget)
	app.Get(base, s.authenticate, serviceRecordReadPermission, s.serviceList)
	app.Post(base, s.authenticate, serviceRecordWritePermission, s.serviceSave)
	app.Get(base+":pk<regex(^[0-9]+$)>/", s.authenticate, serviceRecordReadPermission, s.serviceDetail)
	app.Put(base+":pk<regex(^[0-9]+$)>/", s.authenticate, serviceRecordWritePermission, s.serviceSave)
	app.Get(base+":pk<regex(^[0-9]+$)>/revisions/", s.authenticate, serviceReadPermission, s.serviceArticleRevisions)
	app.Get(base+":pk<regex(^[0-9]+$)>/revisions/:revision<regex(^[0-9]+$)>/", s.authenticate, serviceReadPermission, s.serviceArticleRevision)
	app.Post(base+":pk<regex(^[0-9]+$)>/comments/", s.authenticate, serviceRecordWritePermission, s.serviceAddComment)
	entry := base + ":pk<regex(^[0-9]+$)>/time-entries/"
	app.Get(entry, s.authenticate, serviceRecordReadPermission, s.serviceTimeList)
	app.Post(entry, s.authenticate, serviceRecordWritePermission, s.serviceTimeCreate)
	app.Put(entry+":entry<regex(^[0-9]+$)>/", s.authenticate, serviceRecordWritePermission, s.serviceTimeUpdate)
	app.Delete(entry+":entry<regex(^[0-9]+$)>/", s.authenticate, serviceRecordWritePermission, s.serviceTimeDelete)
}
func serviceKind(c fiber.Ctx) (string, error) {
	k := c.Params("kind")
	if k != "tickets" && k != "articles" && k != "templates" {
		return "", fiber.NewError(404, "Not found.")
	}
	return k, nil
}
func serviceVisible(db *gorm.DB, c fiber.Ctx, kind string) *gorm.DB {
	sites := clientSiteScope(db.Table("clients_site x"), c, false, false).Select("x.id")
	q := db.Table("go_service_record").Where("kind=? AND site_id IN (?)", kind, sites).
		Where("agent_id IS NULL OR agent_id IN (SELECT id FROM agents_agent WHERE site_id IN (?))", sites)
	if kind == "templates" {
		// Personal templates exist only for their owner; everyone else gets 404.
		q = q.Where("owner_id IS NULL OR owner_id=?", principal(c).User.ID)
	}
	return q
}
func serviceLoad(db *gorm.DB, c fiber.Ctx, lock bool) (serviceRecord, error) {
	k, e := serviceKind(c)
	if e != nil {
		return serviceRecord{}, e
	}
	id, e := identifier(c)
	if e != nil {
		return serviceRecord{}, e
	}
	return serviceLoadID(db, c, k, id, lock)
}

// serviceLoadID loads one record within the caller's client/site scope; lock adds FOR UPDATE.
func serviceLoadID(db *gorm.DB, c fiber.Ctx, k string, id int64, lock bool) (serviceRecord, error) {
	var r serviceRecord
	q, e := serviceScopeRecords(serviceVisible(db, c, k), db, c)
	if e != nil {
		return r, e
	}
	q = q.Select("go_service_record.*,"+serviceAssigneeName).Where("go_service_record.id=?", id)
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	e = q.Take(&r).Error
	if errors.Is(e, gorm.ErrRecordNotFound) {
		e = fiber.NewError(404, "Not found.")
	}
	if e == nil && lock && r.MergedIntoID != nil {
		e = fiber.NewError(409, "Dieses Ticket wurde in Ticket #"+strconv.FormatInt(*r.MergedIntoID, 10)+" zusammengeführt.")
	}
	return r, e
}
func (s *Server) serviceList(c fiber.Ctx) error {
	k, e := serviceKind(c)
	if e != nil {
		return e
	}
	page, _ := strconv.Atoi(c.Query("page", "1"))
	if page < 1 || page > 100000 {
		return fiber.NewError(400, "Invalid page.")
	}
	q := serviceVisible(s.DB.WithContext(c.Context()), c, k)
	search := strings.TrimSpace(c.Query("search"))
	if utf8.RuneCountInString(search) > 200 {
		return fiber.NewError(400, "Search too long.")
	}
	if search != "" {
		if k == "articles" {
			q = q.Where("strpos(lower(title || chr(10) || CASE WHEN body_format='tiptap' THEN body_text ELSE body END || chr(10) || category || chr(10) || tags::text),lower(?))>0", search)
		} else {
			q = q.Where("(strpos(lower(title || chr(10) || body || chr(10) || category),lower(?))>0 OR id::text=?)", search, strings.TrimPrefix(search, "#"))
		}
	}
	q, e = serviceScopeRecords(q, s.DB.WithContext(c.Context()), c)
	if e != nil {
		return e
	}
	// Facets use the same site permissions and search as the article list,
	// before applying the category filter or pagination.
	categories := []struct {
		Name  string `json:"name"`
		Count int64  `json:"count"`
	}{}
	if k == "articles" {
		q, e = articleTagQuery(q, c)
		if e != nil {
			return e
		}
		switch c.Query("audience") {
		case "":
		case "internal":
			q = q.Where("NOT portal_visible AND NOT article_draft")
		case "public":
			q = q.Where("portal_visible AND NOT article_draft")
		case "draft":
			q = q.Where("article_draft")
		default:
			return fiber.NewError(400, "Ungültige Sichtbarkeit.")
		}
		if e = q.Session(&gorm.Session{}).Select("category AS name,count(*) AS count").Group("category").Order("lower(category),category").Scan(&categories).Error; e != nil {
			return e
		}
	}
	if category := c.Query("category"); category != "" {
		if k == "articles" && c.Query("subfolders") == "true" {
			// Categories form a folder tree with "/" as separator ("Netzwerk/VPN").
			q = q.Where("(category=? OR left(category, ?)=?)", category, utf8.RuneCountInString(category)+1, category+"/")
		} else {
			q = q.Where("category=?", category)
		}
	}
	if k == "articles" && c.Query("uncategorized") == "true" {
		q = q.Where("category='' OR category IS NULL")
	}
	if k == "templates" {
		switch c.Query("mode") {
		case "":
		case "internal":
			q = q.Where("NOT template_public")
		case "public":
			q = q.Where("template_public")
		default:
			return fiber.NewError(400, "Ungültiger Vorlagentyp.")
		}
	}
	counts := serviceViewCounts{}
	now := time.Now().UTC()
	if k == "tickets" {
		q, e = serviceIncomingChannelQuery(q, c)
		if e != nil {
			return e
		}
		q, e = serviceWorkflowQuery(q, c)
		if e != nil {
			return e
		}
		if c.Query("watching") == "true" {
			q = q.Where("id IN (SELECT record_id FROM go_service_watcher WHERE user_id=?)", principal(c).User.ID)
		}
		if e = q.Session(&gorm.Session{}).Select("count(*) AS total,count(*) FILTER(WHERE status<>'closed') AS active,count(*) FILTER(WHERE status<>'closed' AND assignee_id=?) AS mine,count(*) FILTER(WHERE status<>'closed' AND assignee_id IS NULL) AS unassigned,count(*) FILTER(WHERE status<>'closed' AND due_at<?) AS overdue,count(*) FILTER(WHERE "+serviceSLABreached+") AS sla,count(*) FILTER(WHERE status='closed') AS closed", principal(c).User.ID, now, now, now).Scan(&counts).Error; e != nil {
			return e
		}
		q, e = serviceViewQuery(q, c)
		if e != nil {
			return e
		}
	} else if k == "articles" {
		switch c.Query("sort", "updated") {
		case "updated":
			q = q.Order("updated_at DESC,id DESC")
		case "title":
			q = q.Order("lower(title),id")
		case "oldest":
			q = q.Order("updated_at,id")
		case "manual":
			q = q.Order("article_position,lower(title),id")
		default:
			return fiber.NewError(400, "Ungültige Sortierung.")
		}
	} else {
		q = q.Order("updated_at DESC,id DESC")
	}
	if status := c.Query("status"); status != "" {
		switch status {
		case "open", "progress", "waiting", "closed":
			q = q.Where("status=?", status)
		default:
			return fiber.NewError(400, "Ungültiger Status.")
		}
	}
	rows := []serviceRecord{}
	columns := "id,kind,site_id,agent_id,title,status,priority,category,version,author,created_at,updated_at,portal_visible,article_draft,article_position,portal_client_ids,portal_site_ids,portal_agent_ids,article_software_name,template_public,owner_id,requester_id,assignee_id,team,ticket_type,tags,due_at," + serviceAssigneeName
	if k == "tickets" {
		columns += "," + serviceSLAColumns
	}
	if k == "articles" {
		columns += ",body_format,left(CASE WHEN body_format='tiptap' THEN body_text ELSE body END,280) AS excerpt"
	}
	if e = q.Select(columns).Offset((page - 1) * 50).Limit(51).Find(&rows).Error; e != nil {
		return e
	}
	more := len(rows) > 50
	if more {
		rows = rows[:50]
	}
	if k == "tickets" {
		if e = serviceIncomingChannels(s.DB.WithContext(c.Context()), rows); e != nil {
			return e
		}
		for i := range rows {
			rows[i].SLA = serviceSLAFor(rows[i], now)
		}
	}
	return c.JSON(fiber.Map{"results": rows, "has_more": more, "counts": counts, "categories": categories, "current_user_id": principal(c).User.ID, "can_manage": principal(c).Can("can_manage_sites") || (k == "tickets" && principal(c).Can("can_manage_tickets")), "can_bulk": k == "tickets" && principal(c).Can("can_run_bulk")})
}
func (s *Server) serviceDetail(c fiber.Ctx) error {
	db := s.DB.WithContext(c.Context())
	r, e := serviceLoad(db, c, false)
	if e != nil {
		return e
	}
	comments := []serviceComment{}
	q := db.Table("go_service_comment").Where("record_id=?", r.ID)
	if cursor := c.Query("comments_before"); cursor != "" {
		before, err := strconv.ParseInt(cursor, 10, 64)
		if err != nil || before < 1 {
			return fiber.NewError(400, "Invalid comment cursor.")
		}
		q = q.Where("id<?", before)
	}
	q = q.Select("go_service_comment.*, " + commentAuthorUserID + ", (SELECT id FROM go_service_contact WHERE email=go_service_comment.author AND go_service_comment.source IN ('portal','email')) AS author_contact_id")
	if e = q.Order("id DESC").Limit(201).Find(&comments).Error; e != nil {
		return e
	}
	more := len(comments) > 200
	if more {
		comments = comments[:200]
	}
	if e = fillCommentAuthors(db, comments); e != nil {
		return e
	}
	device, err := s.serviceRecordDevice(c, r.AgentID)
	if err != nil {
		return err
	}
	var minutes int64
	if err := db.Table("go_service_comment").Where("record_id=?", r.ID).Select("COALESCE(sum(minutes),0)").Scan(&minutes).Error; err != nil {
		return err
	}
	entries := []serviceTimeEntry{}
	entriesMore := false
	if r.Kind == "tickets" {
		entries, entriesMore, err = serviceTimePage(db, r.ID, 0)
		if err != nil {
			return err
		}
		var booked int64
		if err = db.Table("go_service_time_entry").Where("record_id=?", r.ID).Select("COALESCE(sum(minutes),0)").Scan(&booked).Error; err != nil {
			return err
		}
		minutes += booked
	}
	r.SLA = serviceSLAFor(r, time.Now().UTC())
	portalAgents, err := servicePortalAgents(db, c, r)
	if err != nil {
		return err
	}
	watchers := []serviceWatcher{}
	sensorContext := []serviceSensorContext{}
	var rating *serviceRating
	if r.Kind == "tickets" {
		if sensorContext, err = serviceSensorContexts(db, r.ID); err != nil {
			return err
		}
		if watchers, err = serviceWatchers(db, r.ID); err != nil {
			return err
		}
		if rating, err = serviceRatingFor(db, r.ID); err != nil {
			return err
		}
	}
	return c.JSON(fiber.Map{"record": r, "comments": comments, "comments_has_more": more, "time_entries": entries, "time_entries_has_more": entriesMore, "total_minutes": minutes, "device": device, "watchers": watchers, "sensor_context": sensorContext, "csat": rating, "portal_agents": portalAgents})
}
func validateServiceRecord(r *serviceRecord) error {
	if r.Kind == "tickets" {
		r.Body = plainServiceText(r.Body)
	}
	r.Title = strings.TrimSpace(r.Title)
	r.Category = strings.TrimSpace(r.Category)
	if r.SiteID < 1 || r.Title == "" || utf8.RuneCountInString(r.Title) > 200 || (r.BodyFormat != "tiptap" && utf8.RuneCountInString(r.Body) > 100000) || strings.TrimSpace(r.Body) == "" || utf8.RuneCountInString(r.Category) > 80 || strings.ContainsRune(r.Title+r.Body+r.Category, 0) {
		return fiber.NewError(400, "Titel, Inhalt und Standort sind erforderlich; Textlängen prüfen.")
	}
	if r.AgentID != nil && *r.AgentID < 1 {
		return fiber.NewError(400, "Invalid agent.")
	}
	switch r.Status {
	case "open", "progress", "waiting", "closed":
	default:
		return fiber.NewError(400, "Invalid status.")
	}
	switch r.Priority {
	case "low", "normal", "high", "urgent":
	default:
		return fiber.NewError(400, "Invalid priority.")
	}
	if r.Kind != "tickets" {
		r.AgentID = nil
		r.Status = "open"
		r.Priority = "normal"
		if r.Kind != "articles" {
			r.PortalVisible = false
		}
		r.RequesterID = nil
	}
	if r.Kind != "articles" {
		for _, field := range r.targetFields() {
			*field = json.RawMessage(`[]`)
		}
		r.ArticleSoftwareName = ""
	} else {
		r.ArticleSoftwareName = strings.TrimSpace(r.ArticleSoftwareName)
		if utf8.RuneCountInString(r.ArticleSoftwareName) > 160 || strings.ContainsRune(r.ArticleSoftwareName, 0) {
			return fiber.NewError(400, "Der Softwarename darf höchstens 160 Zeichen enthalten.")
		}
		targets, err := parseArticleTargets(r)
		if err != nil {
			return err
		}
		if r.PortalVisible && targets.empty() {
			return fiber.NewError(400, "Für die Veröffentlichung mindestens einen Kunden, Standort oder ein Gerät auswählen.")
		}
	}
	if r.Kind != "templates" {
		r.TemplatePublic = false
	}
	if r.Kind != "articles" {
		r.ArticleDraft = false
	}
	if r.Kind == "templates" {
		if err := validateServiceComment(r.Body); err != nil {
			return err
		}
	}
	if err := validateArticleContent(r); err != nil {
		return err
	}
	return validateServiceWorkflow(r)
}
func (s *Server) serviceSave(c fiber.Ctx) error {
	kind, e := serviceKind(c)
	if e != nil {
		return e
	}
	limit := 512 * 1024
	if kind == "articles" {
		limit = 3 * 1024 * 1024
	}
	if len(c.Body()) > limit {
		return fiber.NewError(413, "Document too large.")
	}
	var r serviceRecord
	if json.Unmarshal(c.Body(), &r) != nil {
		return fiber.NewError(400, "Invalid document.")
	}
	r.Kind = kind
	// Clients written before site/device releases existed omit these arrays; an
	// update then keeps the stored values instead of clearing them.
	keepSites, keepAgents := r.PortalSiteIDs == nil, r.PortalAgentIDs == nil
	if e = validateServiceRecord(&r); e != nil {
		return e
	}
	e = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var previousTargets articleTargets
		var previousAgentID *int64
		previousStatus := r.Status
		r.ID = 0
		r.Version = 1
		r.Author = principal(c).User.Username
		r.CreatedAt = time.Now().UTC()
		r.UpdatedAt = r.CreatedAt
		r.PortalClientID = nil
		action := "add"
		if c.Method() == fiber.MethodPut {
			old, e := serviceLoad(tx, c, true)
			if e != nil {
				return e
			}
			if old.Version != r.ExpectedVersion {
				return fiber.NewError(409, "Der Eintrag wurde geändert. Bitte neu laden; Ihre Eingaben bleiben erhalten.")
			}
			if old.SiteID != r.SiteID {
				return fiber.NewError(400, "Der Standort eines bestehenden Eintrags kann nicht geändert werden.")
			}
			previousAgentID = old.AgentID
			if kind == "articles" {
				if keepSites {
					r.PortalSiteIDs = old.PortalSiteIDs
				}
				if keepAgents {
					r.PortalAgentIDs = old.PortalAgentIDs
				}
				if previousTargets, e = parseArticleTargets(&old); e != nil {
					return e
				}
			}
			r.OwnerID = old.OwnerID
			previousStatus = old.Status
			if e := saveArticleRevision(tx, old, ""); e != nil {
				return e
			}
			r.ID = old.ID
			r.Version = old.Version + 1
			r.Author = old.Author
			r.CreatedAt = old.CreatedAt
			r.PortalClientID = old.PortalClientID
			action = "modify"
		}
		if kind == "templates" {
			if c.Method() == fiber.MethodPost && r.OwnerID != nil {
				r.OwnerID = &principal(c).User.ID
			}
			// Shared templates are admin-managed; personal ones are reachable only by their owner (serviceVisible).
			if r.OwnerID == nil {
				if e := serviceDeskAdminPermissionCheck(c); e != nil {
					return e
				}
			}
		} else {
			r.OwnerID = nil
		}
		var site struct{ ID, ClientID int64 }
		if e := clientSiteScope(tx.Table("clients_site x"), c, false, false).Where("x.id=?", r.SiteID).Select("x.id,x.client_id").Clauses(clause.Locking{Strength: "SHARE"}).Take(&site).Error; e != nil {
			if errors.Is(e, gorm.ErrRecordNotFound) {
				return fiber.NewError(404, "Site not found.")
			}
			return e
		}
		if r.PortalClientID == nil {
			r.PortalClientID = &site.ClientID
		}
		if kind == "tickets" && r.PortalVisible && *r.PortalClientID != site.ClientID {
			return fiber.NewError(400, "Die Firmenzuordnung dieses Tickets muss vor einer Portalfreigabe geprüft werden.")
		}
		if kind == "articles" {
			targets, e := parseArticleTargets(&r)
			if e != nil {
				return e
			}
			if r.PortalVisible && targets.empty() {
				return fiber.NewError(400, "Für die Veröffentlichung mindestens einen Kunden, Standort oder ein Gerät auswählen.")
			}
			if e := checkArticleTargetChanges(tx, c, previousTargets, targets); e != nil {
				return e
			}
		}
		agentChanged := (r.AgentID == nil) != (previousAgentID == nil) || r.AgentID != nil && previousAgentID != nil && *r.AgentID != *previousAgentID
		if agentChanged && !principal(c).Can("can_list_agents") && !principal(c).Can("can_edit_agent") {
			return errForbidden()
		}
		if r.AgentID != nil {
			var agent struct{ ID int64 }
			if e := tx.Table("agents_agent").Select("id").Where("id=? AND site_id=?", *r.AgentID, r.SiteID).Clauses(clause.Locking{Strength: "SHARE"}).Take(&agent).Error; e != nil {
				if errors.Is(e, gorm.ErrRecordNotFound) {
					return fiber.NewError(400, "Das Gerät muss zum ausgewählten Standort gehören.")
				}
				return e
			}
		}
		if r.RequesterID != nil {
			var contact serviceContact
			if e := tx.Table("go_service_contact").Where("id=? AND enabled AND client_id=(SELECT client_id FROM clients_site WHERE id=?) AND client_id=(SELECT client_id FROM clients_site WHERE id=site_id)", *r.RequesterID, r.SiteID).Take(&contact).Error; e != nil {
				if errors.Is(e, gorm.ErrRecordNotFound) {
					return fiber.NewError(400, "Der Anfragende muss zum Kunden des Tickets gehören und freigeschaltet sein.")
				}
				return e
			}
		}
		r.AssigneeName = ""
		if r.AssigneeID != nil {
			user, e := serviceAssignable(tx, *r.AssigneeID, r.SiteID)
			if e != nil {
				return e
			}
			r.AssigneeName = user.Username
		}
		if r.ID == 0 {
			if e := tx.Table("go_service_record").Create(&r).Error; e != nil {
				return e
			}
			if kind == "tickets" && r.AssigneeID == nil {
				if e := serviceAutoAssign(tx, r.ID, "staff"); e != nil {
					return e
				}
				if e := tx.Table("go_service_record").Select("assignee_id,team,"+serviceAssigneeName).Where("id=?", r.ID).Take(&r).Error; e != nil {
					return e
				}
			}
		} else {
			if e := tx.Table("go_service_record").Where("id=?", r.ID).Updates(map[string]any{"title": r.Title, "body": r.Body, "body_format": r.BodyFormat, "body_text": r.BodyText, "agent_id": r.AgentID, "status": r.Status, "priority": r.Priority, "category": r.Category, "version": r.Version, "updated_at": r.UpdatedAt, "portal_visible": r.PortalVisible, "portal_client_ids": string(r.PortalClientIDs), "portal_site_ids": string(r.PortalSiteIDs), "portal_agent_ids": string(r.PortalAgentIDs), "article_software_name": r.ArticleSoftwareName, "template_public": r.TemplatePublic, "requester_id": r.RequesterID, "portal_client_id": r.PortalClientID, "assignee_id": r.AssigneeID, "team": r.Team, "ticket_type": r.TicketType, "tags": string(r.Tags), "due_at": r.DueAt, "article_draft": r.ArticleDraft}).Error; e != nil {
				return e
			}
		}
		if e := saveArticleRevision(tx, r, principal(c).User.Username); e != nil {
			return e
		}
		if e := markArticleMedia(tx, r); e != nil {
			return e
		}
		if kind == "tickets" {
			if e := serviceStatusEvent(tx, r.ID, principal(c).User.Username, previousStatus, r.Status); e != nil {
				return e
			}
			var sla serviceRecord
			if e := tx.Table("go_service_record").Select("kind,status,created_at,"+serviceSLAColumns).Where("id=?", r.ID).Take(&sla).Error; e != nil {
				return e
			}
			r.FirstResponseAt, r.ResponseDueAt, r.ResolutionDueAt, r.SLAPausedAt = sla.FirstResponseAt, sla.ResponseDueAt, sla.ResolutionDueAt, sla.SLAPausedAt
			r.SLA = serviceSLAFor(sla, time.Now().UTC())
		}
		return audit.Write(tx, audit.Entry{Username: principal(c).User.Username, ObjectType: "service_desk", Action: action, Message: "Service desk record saved", AfterValue: map[string]any{"id": r.ID, "kind": kind, "version": r.Version, "portal_visible": r.PortalVisible, "portal_client_ids": r.PortalClientIDs, "portal_site_ids": r.PortalSiteIDs, "portal_agent_ids": r.PortalAgentIDs, "article_software_name": r.ArticleSoftwareName, "template_public": r.TemplatePublic, "requester_id": r.RequesterID, "assignee_id": r.AssigneeID, "team": r.Team, "ticket_type": r.TicketType, "due_at": r.DueAt}})
	})
	if e != nil {
		return e
	}
	if c.Method() == fiber.MethodPost {
		c.Status(201)
	}
	return c.JSON(r)
}
func (s *Server) serviceAddComment(c fiber.Ctx) error {
	if len(c.Body()) > 50000 {
		return fiber.NewError(413, "Comment too large.")
	}
	var input struct {
		serviceWorkInput
		Body          string  `json:"body"`
		Public        bool    `json:"public"`
		AttachmentIDs []int64 `json:"attachment_ids"`
	}
	if json.Unmarshal(c.Body(), &input) != nil {
		return fiber.NewError(400, "Invalid comment.")
	}
	attachments, err := attachmentIDs(input.AttachmentIDs)
	if err != nil {
		return err
	}
	input.Body = strings.TrimSpace(input.Body)
	if e := input.serviceWorkInput.validate(); e != nil {
		return e
	}
	var bodyErr error
	input.Body, bodyErr = normalizeTicketComment(input.Body)
	if bodyErr != nil {
		return bodyErr
	}
	var comment serviceComment
	e := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		r, e := serviceLoad(tx, c, true)
		if e != nil {
			return e
		}
		if r.Kind != "tickets" {
			return fiber.NewError(405, "Comments are only supported for tickets.")
		}
		if input.Public && !r.PortalVisible {
			return fiber.NewError(409, "Dieses Ticket ist nicht für das Kundenportal freigegeben.")
		}
		comment = serviceComment{RecordID: r.ID, Body: input.Body, Public: input.Public, Minutes: input.Minutes, Author: principal(c).User.Username, CreatedAt: time.Now().UTC()}
		updates, e := input.serviceWorkInput.updates(r, comment.CreatedAt)
		if e != nil {
			return e
		}
		if e = tx.Table("go_service_comment").Create(&comment).Error; e != nil {
			return e
		}
		if e = linkStaffAttachments(tx, r.ID, comment.ID, comment.Author, attachments, comment.Public); e != nil {
			return e
		}
		if e = recordMentions(tx, r, comment.ID, comment.Author, comment.Body); e != nil {
			return e
		}
		if e = tx.Table("go_service_record").Where("id=?", r.ID).Updates(updates).Error; e != nil {
			return e
		}
		if comment.Public && r.PortalVisible && r.RequesterID != nil {
			if e = tx.Exec("INSERT INTO go_service_outbound(record_id,recipient_id,body) VALUES(?,?,?)", r.ID, *r.RequesterID, comment.Body).Error; e != nil {
				return e
			}
		}
		if comment.Public {
			if e = serviceWatchEvent(tx, r.ID, comment.Author, "Öffentliche Antwort von "+comment.Author); e != nil {
				return e
			}
		}
		if e = serviceStatusEvent(tx, r.ID, comment.Author, r.Status, input.Status); e != nil {
			return e
		}
		return audit.Write(tx, audit.Entry{Username: comment.Author, ObjectType: "service_desk", Action: "add", Message: "Ticket comment added", AfterValue: map[string]any{"id": r.ID, "comment_id": comment.ID, "public": comment.Public, "minutes": comment.Minutes, "status": input.Status, "attachment_ids": attachments}})
	})
	if e != nil {
		return e
	}
	return c.Status(201).JSON(comment)
}

func validateServiceComment(body string) error {
	if strings.HasPrefix(body, servicemail.RichPrefix) || strings.TrimSpace(body) == "" || utf8.RuneCountInString(body) > 10000 || strings.ContainsRune(body, 0) {
		return fiber.NewError(400, "Kommentar benötigt 1–10000 Zeichen.")
	}
	return nil
}

func (s *Server) serviceDevices(c fiber.Ctx) error {
	if !principal(c).Can("can_list_agents") && !principal(c).Can("can_edit_agent") {
		return c.JSON([]any{})
	}
	site, e := strconv.ParseInt(c.Query("site"), 10, 64)
	if e != nil || site < 1 {
		return fiber.NewError(400, "Invalid site.")
	}
	rows := []struct {
		ID       int64  `json:"id"`
		Hostname string `json:"hostname"`
	}{}
	q := s.DB.WithContext(c.Context()).Table("agents_agent a").Joins("JOIN clients_site s ON s.id=a.site_id")
	e = agentScope(q, c).Where("a.site_id=?", site).Select("a.id,a.hostname").Order("a.hostname,a.id").Find(&rows).Error
	if e != nil {
		return e
	}
	return c.JSON(rows)
}
