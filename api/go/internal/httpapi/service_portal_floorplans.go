package httpapi

import (
	"encoding/json"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Customer admins see and edit floor plans that staff explicitly shared with
// their client. Everything outside that scope answers 404 so plan existence
// does not leak; the admin flag is re-read from the session row per request.
func (s *Server) registerPortalFloorplans(app *fiber.App, base string, writeRate fiber.Handler) {
	plans := base + "/floorplans/"
	plan := plans + ":pk<regex(^[0-9]+$)>/"
	photos := plan + "devices/:asset<regex(^[0-9]+$)>/photos/"
	app.Get(plans, s.portalAuthenticate, portalAdminGuard, s.portalFloorplanList)
	app.Get(plan, s.portalAuthenticate, portalAdminGuard, s.portalFloorplanDetail)
	app.Put(plan, s.portalAuthenticate, portalAdminGuard, writeRate, s.portalFloorplanSave)
	app.Get(plan+"background/", s.portalAuthenticate, portalAdminGuard, s.portalFloorplanBackground)
	app.Get(photos, s.portalAuthenticate, portalAdminGuard, s.portalDevicePhotos)
	app.Post(photos, s.portalAuthenticate, portalAdminGuard, writeRate, s.portalDevicePhotoUpload)
	app.Get(photos+":attachment<regex(^[0-9]+$)>/", s.portalAuthenticate, portalAdminGuard, s.portalDevicePhotoDownload)
	app.Post(plan+"devices/:asset<regex(^[0-9]+$)>/power/", s.portalAuthenticate, portalAdminGuard, writeRate, s.portalDevicePowerAction)
}

// Device sessions share a machine, never a person, so they never get plan access.
func portalCustomerAdmin(contact serviceContact) bool {
	return contact.AgentID == nil && contact.Enabled && contact.CustomerAdmin
}

func portalAdminGuard(c fiber.Ctx) error {
	if !portalCustomerAdmin(portalContact(c)) {
		return fiber.NewError(404, "Nicht gefunden.")
	}
	return c.Next()
}

func portalClientSites(db *gorm.DB, clientID int64) *gorm.DB {
	return db.Table("clients_site").Select("id").Where("client_id=?", clientID)
}

func portalFloorplans(db *gorm.DB, contact serviceContact) *gorm.DB {
	return db.Table("go_inventory_floorplan").Where("customer_shared AND site_id IN (?)", portalClientSites(db, contact.ClientID))
}

func portalFloorplanAssets(db *gorm.DB, contact serviceContact) *gorm.DB {
	return scopedInventoryAssets(db, portalClientSites(db, contact.ClientID), []int64{contact.ClientID})
}

func portalFloorplan(db *gorm.DB, c fiber.Ctx, lock bool) (inventoryFloorplan, error) {
	id, err := identifier(c)
	if err != nil {
		return inventoryFloorplan{}, err
	}
	contact := portalContact(c)
	return loadScopedFloorplan(db, portalFloorplans(db, contact), portalFloorplanAssets(db, contact), id, lock)
}

type portalFloorplanDevice struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Category string `json:"category"`
	// Online and the estimated Watts exist for agent devices only; PoEWatts is the
	// measured total a switch delivers over PoE (not its own draw).
	Online    *bool `json:"online,omitempty"`
	Watts     *int  `json:"watts,omitempty"`
	Estimated bool  `json:"estimated,omitempty"`
	PoEWatts  *int  `json:"poe_watts,omitempty"`
	// PowerLocked hides the power buttons: staff locked the agent or it is a server.
	PowerLocked bool `json:"power_locked,omitempty"`
	// Supplies are the latest toner/ink levels of an SNMP printer.
	Supplies []printerSupply `json:"supplies,omitempty" gorm:"-"`
	// Source columns for the power fields; never serialized.
	MonitoringType *string         `json:"-"`
	LastSeen       *time.Time      `json:"-"`
	OfflineTime    int64           `json:"-"`
	CompSys        json.RawMessage `json:"-"`
	PoEPower       json.RawMessage `json:"-" gorm:"column:poe_power"`
	PrinterID      *int64          `json:"-"`
}

// portalFloorplanView is the complete customer projection: plan geometry and
// device display names only, never serials, addresses, notes or source links.
type portalFloorplanView struct {
	ID                int64                   `json:"id"`
	Name              string                  `json:"name"`
	Building          string                  `json:"building"`
	SiteName          string                  `json:"site_name"`
	Width             float64                 `json:"width"`
	Height            float64                 `json:"height"`
	Version           int64                   `json:"version"`
	UpdatedAt         time.Time               `json:"updated_at"`
	HasBackground     bool                    `json:"has_background"`
	BackgroundOpacity float64                 `json:"background_opacity"`
	SymbolScale       float64                 `json:"symbol_scale"`
	MetersPerUnit     *float64                `json:"meters_per_unit"`
	Rooms             []floorplanRoom         `json:"rooms"`
	Racks             []floorplanRack         `json:"racks"`
	Panels            []floorplanPanel        `json:"panels"`
	Placements        []floorplanPlacement    `json:"placements"`
	Devices           []portalFloorplanDevice `json:"devices"`
	CanPowerDevices   bool                    `json:"can_power_devices"`
}

func portalFloorplanResponse(db *gorm.DB, contact serviceContact, plan inventoryFloorplan) (portalFloorplanView, error) {
	view := portalFloorplanView{ID: plan.ID, Name: plan.Name, Building: plan.Building, Width: plan.Width, Height: plan.Height, Version: plan.Version, UpdatedAt: plan.UpdatedAt,
		HasBackground: plan.BackgroundID != nil, BackgroundOpacity: plan.BackgroundOpacity, SymbolScale: plan.SymbolScale, MetersPerUnit: plan.MetersPerUnit, Rooms: plan.Rooms, Racks: plan.Racks, Panels: plan.Panels, Placements: plan.Placements, Devices: []portalFloorplanDevice{}}
	if view.Rooms == nil {
		view.Rooms = []floorplanRoom{}
	}
	if view.Racks == nil {
		view.Racks = []floorplanRack{}
	}
	if view.Panels == nil {
		view.Panels = []floorplanPanel{}
	}
	if err := db.Table("clients_site").Where("id=?", plan.Site).Select("name").Scan(&view.SiteName).Error; err != nil {
		return view, err
	}
	// Placeable devices: this site's devices not already located on another plan.
	err := portalDeviceSources(portalFloorplanAssets(db, contact).Where("a.site_id=? AND NOT EXISTS (SELECT 1 FROM go_inventory_placement p WHERE p.asset_id=a.id AND p.plan_id<>?)", plan.Site, plan.ID)).
		Order("a.name, a.id").Limit(5000).Find(&view.Devices).Error
	if err != nil {
		return view, err
	}
	now := time.Now()
	printers := []int64{}
	for i := range view.Devices {
		view.Devices[i].fillPower(now)
		if view.Devices[i].PrinterID != nil {
			printers = append(printers, *view.Devices[i].PrinterID)
		}
	}
	supplies, err := latestPrinterSupplies(db, printers)
	for i, d := range view.Devices {
		if d.PrinterID != nil {
			view.Devices[i].Supplies = supplies[*d.PrinterID]
		}
	}
	view.CanPowerDevices = portalDevicePower(contact)
	return view, err
}

func (s *Server) portalFloorplanList(c fiber.Ctx) error {
	db := s.DB.WithContext(c.Context())
	rows := []struct {
		ID        int64     `json:"id"`
		Name      string    `json:"name"`
		Building  string    `json:"building"`
		SiteName  string    `json:"site_name"`
		Width     float64   `json:"width"`
		Height    float64   `json:"height"`
		Version   int64     `json:"version"`
		UpdatedAt time.Time `json:"updated_at"`
	}{}
	err := portalFloorplans(db, portalContact(c)).Joins("JOIN clients_site site ON site.id=go_inventory_floorplan.site_id").
		Select("go_inventory_floorplan.id, go_inventory_floorplan.name, go_inventory_floorplan.building, site.name AS site_name, go_inventory_floorplan.width, go_inventory_floorplan.height, go_inventory_floorplan.version, go_inventory_floorplan.updated_at").
		Order("site.name, go_inventory_floorplan.building, go_inventory_floorplan.name, go_inventory_floorplan.id").Find(&rows).Error
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"results": rows})
}

func (s *Server) portalFloorplanDetail(c fiber.Ctx) error {
	db := s.DB.WithContext(c.Context())
	plan, err := portalFloorplan(db, c, false)
	if err != nil {
		return err
	}
	view, err := portalFloorplanResponse(db, portalContact(c), plan)
	if err != nil {
		return err
	}
	return c.JSON(view)
}

// portalFloorplanSave lets customer admins change rooms and free-standing device
// placements. Plan properties, background, sharing, racks and panels stay staff-only;
// rack populations are carried over unchanged.
func (s *Server) portalFloorplanSave(c fiber.Ctx) error {
	var input struct {
		ExpectedVersion int64                `json:"expected_version"`
		Rooms           []floorplanRoom      `json:"rooms"`
		Placements      []floorplanPlacement `json:"placements"`
	}
	if len(c.Body()) > 512*1024 {
		return fiber.NewError(413, "Plan is too large.")
	}
	if err := json.Unmarshal(c.Body(), &input); err != nil {
		return fiber.NewError(400, "Ungültiger Plan.")
	}
	contact := portalContact(c)
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		old, err := portalFloorplan(tx, c, true)
		if err != nil {
			return err
		}
		if err := checkFloorplanEdit(tx, old, input.ExpectedVersion); err != nil {
			return err
		}
		doc := old
		doc.Rooms, doc.Placements = input.Rooms, []floorplanPlacement{}
		racked := map[int64]bool{}
		for _, placement := range old.Placements {
			if placement.RackID != "" {
				racked[placement.AssetID] = true
				doc.Placements = append(doc.Placements, placement)
			}
		}
		for _, placement := range input.Placements {
			if racked[placement.AssetID] {
				continue
			}
			if placement.RackID != "" || placement.UStart != 0 || placement.UHeight != 0 {
				return fiber.NewError(400, "Rack-Belegungen können nur von QDT geändert werden.")
			}
			doc.Placements = append(doc.Placements, placement)
		}
		if err := validateFloorplan(&doc); err != nil {
			return err
		}
		var site struct{ ID int64 }
		if err := tx.Table("clients_site").Where("id=? AND client_id=?", doc.Site, contact.ClientID).Clauses(clause.Locking{Strength: "SHARE"}).Take(&site).Error; err != nil {
			return lookupError(err, "Site")
		}
		if err := lockFloorplanAssets(portalFloorplanAssets(tx, contact), doc); err != nil {
			return err
		}
		doc.Version, doc.UpdatedAt = old.Version+1, time.Now().UTC()
		if err := storeFloorplan(tx, &doc); err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: contact.Email, ObjectType: "inventory", Action: "modify", BeforeValue: floorplanAuditValue(old), AfterValue: floorplanAuditValue(doc),
			Message: "Customer portal floorplan saved", DebugInfo: portalAuditInfo(c, contact)})
	})
	if err != nil {
		return floorplanSaveError(err)
	}
	return s.portalFloorplanDetail(c)
}

func portalAuditInfo(c fiber.Ctx, contact serviceContact) map[string]any {
	return map[string]any{"portal_contact_id": contact.ID, "url": c.Path(), "method": c.Method(), "ip": clientIP(c)}
}

func (s *Server) portalFloorplanBackground(c fiber.Ctx) error {
	attachmentHeaders(c)
	db := s.attachmentDB(c)
	plan, err := portalFloorplan(db, c, false)
	if err != nil {
		return err
	}
	if plan.BackgroundID == nil {
		return fiber.NewError(404, "Not found.")
	}
	return s.sendFloorplanBackground(c, db, plan.ID, *plan.BackgroundID)
}

func portalPhoto(name string) bool {
	return slices.Contains([]string{".png", ".jpg", ".jpeg", ".webp", ".gif"}, strings.ToLower(path.Ext(name)))
}

// portalPhotoAsset admits only devices placed on a shared plan of the contact's client.
func portalPhotoAsset(db *gorm.DB, c fiber.Ctx, lock bool) (int64, error) {
	asset, err := strconv.ParseInt(c.Params("asset"), 10, 64)
	if err != nil {
		return 0, fiber.NewError(404, "Not found.")
	}
	plan, err := portalFloorplan(db, c, false)
	if err != nil {
		return 0, err
	}
	if !slices.ContainsFunc(plan.Placements, func(p floorplanPlacement) bool { return p.AssetID == asset }) {
		return 0, fiber.NewError(404, "Not found.")
	}
	if lock {
		var row struct{ ID int64 }
		if err := portalFloorplanAssets(db, portalContact(c)).Where("a.id=? AND a.site_id=?", asset, plan.Site).Select("a.id").Clauses(clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: "a"}}).Take(&row).Error; err != nil {
			return 0, lookupError(err, "Asset")
		}
	}
	return asset, nil
}

func (s *Server) portalDevicePhotos(c fiber.Ctx) error {
	attachmentHeaders(c)
	db := s.attachmentDB(c)
	asset, err := portalPhotoAsset(db, c, false)
	if err != nil {
		return err
	}
	photos, err := s.listAssetAttachments(db, asset, true)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"results": photos})
}

func (s *Server) portalDevicePhotoDownload(c fiber.Ctx) error {
	attachmentHeaders(c)
	db := s.attachmentDB(c)
	asset, err := portalPhotoAsset(db, c, false)
	if err != nil {
		return err
	}
	id, err := attachmentID(c)
	if err != nil {
		return err
	}
	return s.sendAssetAttachment(c, db, asset, id, true)
}

func (s *Server) portalDevicePhotoUpload(c fiber.Ctx) error {
	attachmentHeaders(c)
	db := s.attachmentDB(c)
	if _, err := portalPhotoAsset(db, c, false); err != nil {
		return err
	}
	upload, err := s.readEncryptedAttachment(c, true)
	if err != nil {
		return err
	}
	contact := portalContact(c)
	now := time.Now().UTC()
	var id int64
	err = db.Transaction(func(tx *gorm.DB) error {
		asset, err := portalPhotoAsset(tx, c, true)
		if err != nil {
			return err
		}
		source := "portal"
		if id, err = insertAssetAttachment(tx, asset, upload, now, nil, &source); err != nil {
			return err
		}
		actor := "Kundenportal: " + contact.Email
		if err := assetAttachmentEvent(tx, asset, id, false, nil, actor); err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: contact.Email, ObjectType: "inventory", Action: "add", AfterValue: map[string]any{"asset_id": asset, "attachment_id": id, "size": upload.size},
			Message: "Customer portal device photo added", DebugInfo: portalAuditInfo(c, contact)})
	})
	if err != nil {
		return err
	}
	return c.Status(201).JSON(fiber.Map{"id": id, "name": upload.name, "size": upload.size, "uploaded_at": now.Format(time.RFC3339Nano)})
}
