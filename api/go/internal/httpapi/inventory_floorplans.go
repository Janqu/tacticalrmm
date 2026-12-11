package httpapi

import (
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type floorplanRoom struct {
	ID       string             `json:"id"`
	Name     string             `json:"name"`
	Number   string             `json:"number"`
	X        float64            `json:"x"`
	Y        float64            `json:"y"`
	Width    float64            `json:"width"`
	Height   float64            `json:"height"`
	Vertices []floorplanPoint   `json:"vertices,omitempty"`
	Openings []floorplanOpening `json:"openings,omitempty"`
	Fixtures []floorplanFixture `json:"fixtures,omitempty"`
}
type floorplanFixture struct {
	ID      string  `json:"id"`
	Kind    string  `json:"kind"`
	Label   string  `json:"label"`
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	PanelID string  `json:"panel_id,omitempty"`
	Port    int     `json:"port,omitempty"`
	// Access points only: linked inventory asset, coverage radius in plan units, SSID.
	AssetID int64   `json:"asset_id,omitempty"`
	Radius  float64 `json:"radius,omitempty"`
	SSID    string  `json:"ssid,omitempty"`
}
type floorplanPoint struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}
type floorplanOpening struct {
	ID        string  `json:"id"`
	Kind      string  `json:"kind"`
	WallIndex int     `json:"wall_index"`
	Offset    float64 `json:"offset"`
	Width     float64 `json:"width"`
	// Doors only: hinge "start"/"end" of the opening, swing "in"/"out" of the room.
	Hinge string `json:"hinge,omitempty"`
	Swing string `json:"swing,omitempty"`
}
type floorplanPlacement struct {
	AssetID int64   `json:"asset_id" gorm:"primaryKey"`
	PlanID  int64   `json:"-"`
	RoomID  string  `json:"room_id"`
	Icon    string  `json:"icon"`
	RackID  string  `json:"rack_id"`
	UStart  int     `json:"u_start" gorm:"column:u_start"`
	UHeight int     `json:"u_height" gorm:"column:u_height"`
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
}

// floorplanPanel is a patch panel (network sockets) or a distribution board (power
// sockets); sockets name it with panel_id and the port or circuit number.
type floorplanPanel struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Ports  int    `json:"ports"`
	RackID string `json:"rack_id"`
}
type floorplanRack struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Units  int     `json:"units"`
	RoomID string  `json:"room_id"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
}
type inventoryFloorplan struct {
	ID                int64                `json:"id" gorm:"primaryKey"`
	Site              int64                `json:"site" gorm:"column:site_id"`
	Name              string               `json:"name"`
	Building          string               `json:"building"`
	Width             float64              `json:"width"`
	Height            float64              `json:"height"`
	Rooms             []floorplanRoom      `json:"rooms" gorm:"serializer:json;type:jsonb"`
	Racks             []floorplanRack      `json:"racks" gorm:"serializer:json;type:jsonb"`
	Panels            []floorplanPanel     `json:"panels" gorm:"serializer:json;type:jsonb"`
	Placements        []floorplanPlacement `json:"placements" gorm:"-"`
	Version           int64                `json:"version"`
	UpdatedAt         time.Time            `json:"updated_at"`
	ExpectedVersion   int64                `json:"expected_version,omitempty" gorm:"-"`
	BackgroundID      *int64               `json:"background_id"`
	BackgroundOpacity float64              `json:"background_opacity"`
	SymbolScale       float64              `json:"symbol_scale"`
	MetersPerUnit     *float64             `json:"meters_per_unit"`
	CustomerShared    bool                 `json:"customer_shared"`
}

func (s *Server) registerInventoryFloorplans(app *fiber.App) {
	base := "/qdt_inventory/plans/"
	app.Get(base, s.authenticate, inventoryReadPermission, s.inventoryFloorplans)
	app.Post(base, s.authenticate, inventoryWritePermission, s.inventorySaveFloorplan)
	app.Get(base+":pk<regex(^[0-9]+$)>/", s.authenticate, inventoryReadPermission, s.inventoryFloorplanDetail)
	app.Put(base+":pk<regex(^[0-9]+$)>/", s.authenticate, inventoryWritePermission, s.inventorySaveFloorplan)
	app.Post(base+":pk<regex(^[0-9]+$)>/backgrounds/", s.authenticate, inventoryWritePermission, s.inventoryBackgroundUpload)
	app.Get(base+":pk<regex(^[0-9]+$)>/backgrounds/:background<regex(^[0-9]+$)>/", s.authenticate, inventoryReadPermission, s.inventoryBackgroundDownload)
}

func visibleFloorplans(db *gorm.DB, c fiber.Ctx) *gorm.DB {
	sites := clientSiteScope(db.Table("clients_site x"), c, false, false).Select("x.id")
	return db.Table("go_inventory_floorplan").Where("site_id IN (?)", sites)
}

func (s *Server) inventoryFloorplans(c fiber.Ctx) error {
	site, err := strconv.ParseInt(c.Query("site"), 10, 64)
	if err != nil || site <= 0 {
		return fiber.NewError(400, "A positive site ID is required.")
	}
	plans := []inventoryFloorplan{}
	if err := visibleFloorplans(s.DB.WithContext(c.Context()), c).Select("id, site_id, name, building, width, height, version, updated_at, customer_shared").Where("site_id=?", site).Order("building, name, id").Find(&plans).Error; err != nil {
		return err
	}
	return c.JSON(plans)
}

func loadFloorplan(db *gorm.DB, c fiber.Ctx, id int64, lock bool) (inventoryFloorplan, error) {
	return loadScopedFloorplan(db, visibleFloorplans(db, c), inventoryVisibleAssets(db, c), id, lock)
}

// loadScopedFloorplan returns a plan from plans with only the placements of assets in scope.
func loadScopedFloorplan(db, plans, assets *gorm.DB, id int64, lock bool) (inventoryFloorplan, error) {
	var plan inventoryFloorplan
	q := plans.Where("id=?", id)
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := q.Take(&plan).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return plan, fiber.NewError(404, "Not found.")
		}
		return plan, err
	}
	plan.Placements = []floorplanPlacement{}
	err := db.Table("go_inventory_placement").Where("plan_id=? AND asset_id IN (?)", id, assets.Where("a.site_id=?", plan.Site).Select("a.id")).Order("asset_id").Find(&plan.Placements).Error
	return plan, err
}

func (s *Server) inventoryFloorplanDetail(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	plan, err := loadFloorplan(s.DB.WithContext(c.Context()), c, id, false)
	if err != nil {
		return err
	}
	return c.JSON(plan)
}

var floorplanRoomID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func validateFloorplan(p *inventoryFloorplan) error {
	bad := func(message string) error { return fiber.NewError(400, message) }
	text := func(s string, max int) bool { return !strings.ContainsRune(s, 0) && utf8.RuneCountInString(s) <= max }
	finite := func(n float64) bool { return !math.IsNaN(n) && !math.IsInf(n, 0) }
	p.Name, p.Building = strings.TrimSpace(p.Name), strings.TrimSpace(p.Building)
	if !finite(p.BackgroundOpacity) || p.BackgroundOpacity < 0 || p.BackgroundOpacity > 1 || (p.BackgroundID != nil && *p.BackgroundID <= 0) {
		return bad("Invalid background settings.")
	}
	if p.SymbolScale == 0 {
		p.SymbolScale = 1
	}
	if !finite(p.SymbolScale) || p.SymbolScale < 0.25 || p.SymbolScale > 4 {
		return bad("Die Symbolgröße muss zwischen 25 % und 400 % liegen.")
	}
	if m := p.MetersPerUnit; m != nil && (!finite(*m) || *m < 0.0001 || *m > 1000) {
		return bad("Der Maßstab muss zwischen 0,0001 und 1000 Metern je Planeinheit liegen.")
	}
	if p.Site <= 0 || p.Name == "" || !text(p.Name, 120) || !text(p.Building, 120) {
		return bad("Site and a plan name of at most 120 characters are required.")
	}
	if !finite(p.Width) || !finite(p.Height) || p.Width < 100 || p.Width > 10000 || p.Height < 100 || p.Height > 10000 {
		return bad("Plan dimensions must be between 100 and 10000.")
	}
	if len(p.Rooms) > 200 || len(p.Placements) > 2000 {
		return bad("A plan supports at most 200 rooms and 2000 devices.")
	}
	rooms := map[string]floorplanRoom{}
	numbers := map[string]bool{}
	for i := range p.Rooms {
		r := &p.Rooms[i]
		r.Name, r.Number = strings.TrimSpace(r.Name), strings.TrimSpace(r.Number)
		if !floorplanRoomID.MatchString(r.ID) || r.Name == "" || !text(r.Name, 120) || !text(r.Number, 64) {
			return bad("Each room requires a valid unique ID and name.")
		}
		if _, exists := rooms[r.ID]; exists {
			return bad("Duplicate room ID.")
		}
		if r.Number != "" && numbers[strings.ToLower(r.Number)] {
			return bad("Room numbers must be unique within a plan.")
		}
		numbers[strings.ToLower(r.Number)] = true
		if err := validateRoomGeometry(r, p.Width, p.Height); err != nil {
			return err
		}
		if !finite(r.X) || !finite(r.Y) || !finite(r.Width) || !finite(r.Height) || r.X < 0 || r.Y < 0 || r.Width <= 0 || r.Height <= 0 || r.X+r.Width > p.Width || r.Y+r.Height > p.Height {
			return bad("Rooms must fit inside the plan.")
		}
		rooms[r.ID] = *r
	}
	if err := validateFloorplanRacks(p, rooms); err != nil {
		return err
	}
	assets := map[int64]bool{}
	for _, a := range p.Placements {
		if !slices.Contains([]string{"", "computer", "server", "printer", "switch", "firewall", "display", "phone", "access_point", "router", "ups", "nas", "rack", "other"}, a.Icon) {
			return bad("Unsupported device icon.")
		}
		if a.AssetID <= 0 || assets[a.AssetID] {
			return bad("Each device may be placed only once.")
		}
		assets[a.AssetID] = true
		if !finite(a.X) || !finite(a.Y) || a.X < 0 || a.Y < 0 || a.X > p.Width || a.Y > p.Height {
			return bad("Device coordinates must fit inside the plan.")
		}
		if a.RoomID != "" {
			r, ok := rooms[a.RoomID]
			if !ok || !floorplanContains(roomVertices(r), floorplanPoint{a.X, a.Y}) {
				return bad("Device must be inside its selected room.")
			}
		}
	}
	if p.Rooms == nil {
		p.Rooms = []floorplanRoom{}
	}
	if p.Placements == nil {
		p.Placements = []floorplanPlacement{}
	}
	return nil
}

func (s *Server) inventorySaveFloorplan(c fiber.Ctx) error {
	if len(c.Body()) > 512*1024 {
		return fiber.NewError(413, "Plan is too large.")
	}
	input := inventoryFloorplan{BackgroundOpacity: 1, SymbolScale: 1}
	if err := json.Unmarshal(c.Body(), &input); err != nil {
		return fiber.NewError(400, "Invalid plan document.")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(c.Body(), &fields); err != nil {
		return fiber.NewError(400, "Invalid plan document.")
	}
	if err := validateFloorplan(&input); err != nil {
		return err
	}
	id := int64(0)
	if c.Method() == fiber.MethodPut {
		var err error
		id, err = identifier(c)
		if err != nil {
			return err
		}
	}
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var before map[string]any
		version := int64(1)
		if id != 0 {
			old, err := loadFloorplan(tx, c, id, true)
			if err != nil {
				return err
			}
			if input.Site != old.Site {
				return fiber.NewError(400, "A plan cannot be moved to another site.")
			}
			if err := checkFloorplanEdit(tx, old, input.ExpectedVersion); err != nil {
				return err
			}
			if len(fields["symbol_scale"]) == 0 {
				input.SymbolScale = old.SymbolScale // older editors do not send it
			}
			if len(fields["meters_per_unit"]) == 0 {
				input.MetersPerUnit = old.MetersPerUnit
			}
			if old.BackgroundID != nil && len(fields["background_id"]) == 0 {
				return fiber.NewError(409, "Der Plan enthält eine Vorlage. Bitte den aktuellen Editor laden.")
			}
			if len(old.Racks) > 0 && (len(fields["racks"]) == 0 || string(fields["racks"]) == "null") {
				return fiber.NewError(409, "Der Plan enthält Racks. Bitte die aktuelle Editor-Version laden, bevor Sie speichern.")
			}
			if len(old.Panels) > 0 && (len(fields["panels"]) == 0 || string(fields["panels"]) == "null") {
				return fiber.NewError(409, "Der Plan enthält Patchpanels. Bitte die aktuelle Editor-Version laden, bevor Sie speichern.")
			}
			// Editors predating customer sharing must not silently revoke it.
			if len(fields["customer_shared"]) == 0 {
				input.CustomerShared = old.CustomerShared
			}
			version = old.Version + 1
			before = floorplanAuditValue(old)
		}
		var site struct{ ID int64 }
		scope := clientSiteScope(tx.Table("clients_site x"), c, false, false).Select("x.id")
		if err := tx.Table("clients_site").Where("id=? AND id IN (?)", input.Site, scope).Clauses(clause.Locking{Strength: "SHARE"}).Take(&site).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fiber.NewError(404, "Site not found.")
			}
			return err
		}
		if err := lockFloorplanAssets(inventoryVisibleAssets(tx, c), input); err != nil {
			return err
		}
		input.ID, input.Version, input.UpdatedAt = id, version, time.Now().UTC()
		if input.BackgroundID != nil {
			var count int64
			if err := tx.Table("go_inventory_planbackground").Where("id=? AND plan_id=?", *input.BackgroundID, id).Count(&count).Error; err != nil {
				return err
			}
			if id == 0 || count != 1 {
				return fiber.NewError(400, "Die Vorlage gehört nicht zu diesem Plan.")
			}
		}
		if id == 0 {
			if err := tx.Table("go_inventory_floorplan").Create(&input).Error; err != nil {
				return err
			}
			id = input.ID
			if err := replaceFloorplanPlacements(tx, &input); err != nil {
				return err
			}
		} else if err := storeFloorplan(tx, &input); err != nil {
			return err
		}
		action := "modify"
		if c.Method() == fiber.MethodPost {
			action = "add"
		}
		after := floorplanAuditValue(input)
		after["site"] = input.Site
		return audit.Write(tx, audit.Entry{Username: principal(c).User.Username, ObjectType: "inventory", Action: action, BeforeValue: before, AfterValue: after, Message: "Floorplan saved"})
	})
	if err != nil {
		return floorplanSaveError(err)
	}
	input.ExpectedVersion = 0
	if c.Method() == fiber.MethodPost {
		c.Status(201)
	}
	return c.JSON(input)
}

// checkFloorplanEdit applies the optimistic version check shared by staff and portal
// edits. Placements of assets outside the editor's scope would be dropped by a
// save, so such plans must be resolved by an administrator first.
func checkFloorplanEdit(tx *gorm.DB, old inventoryFloorplan, expected int64) error {
	if expected != old.Version {
		return fiber.NewError(409, "Der Plan wurde geändert. Bitte neu laden.")
	}
	var placed int64
	if err := tx.Table("go_inventory_placement").Where("plan_id=?", old.ID).Count(&placed).Error; err != nil {
		return err
	}
	if placed != int64(len(old.Placements)) {
		return fiber.NewError(409, "Der Plan enthält nicht mehr zugängliche Geräte. Ein Administrator muss die Zuordnungen prüfen.")
	}
	return nil
}

// lockFloorplanAssets locks the placed assets in ID order so site moves cannot
// race ownership validation; every asset must be in assets and on the plan's site.
func lockFloorplanAssets(assets *gorm.DB, p inventoryFloorplan) error {
	ids := make([]int64, 0, len(p.Placements))
	seen := map[int64]bool{}
	for _, placement := range p.Placements {
		ids, seen[placement.AssetID] = append(ids, placement.AssetID), true
	}
	// Access points may link an asset that is also placed; each ID is checked once.
	for _, room := range p.Rooms {
		for _, f := range room.Fixtures {
			if f.AssetID != 0 && !seen[f.AssetID] {
				ids, seen[f.AssetID] = append(ids, f.AssetID), true
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var found []struct{ ID int64 }
	if err := assets.Where("a.site_id=? AND a.id IN (?)", p.Site, ids).Select("a.id").Order("a.id").Clauses(clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: "a"}}).Find(&found).Error; err != nil {
		return err
	}
	if len(found) != len(ids) {
		return fiber.NewError(400, "All devices must belong to this site and be visible.")
	}
	return nil
}

// storeFloorplan writes a validated document over an existing, locked plan.
func storeFloorplan(tx *gorm.DB, p *inventoryFloorplan) error {
	rooms, err := json.Marshal(p.Rooms)
	if err != nil {
		return err
	}
	racks, err := json.Marshal(p.Racks)
	if err != nil {
		return err
	}
	panels, err := json.Marshal(p.Panels)
	if err != nil {
		return err
	}
	if err := tx.Table("go_inventory_floorplan").Where("id=?", p.ID).Updates(map[string]any{"name": p.Name, "building": p.Building, "width": p.Width, "height": p.Height, "rooms": string(rooms), "racks": string(racks), "panels": string(panels), "version": p.Version, "updated_at": p.UpdatedAt, "background_id": p.BackgroundID, "background_opacity": p.BackgroundOpacity, "symbol_scale": p.SymbolScale, "meters_per_unit": p.MetersPerUnit, "customer_shared": p.CustomerShared}).Error; err != nil {
		return err
	}
	return replaceFloorplanPlacements(tx, p)
}

func replaceFloorplanPlacements(tx *gorm.DB, p *inventoryFloorplan) error {
	if err := tx.Table("go_inventory_placement").Where("plan_id=?", p.ID).Delete(&floorplanPlacement{}).Error; err != nil {
		return err
	}
	for i := range p.Placements {
		p.Placements[i].PlanID = p.ID
	}
	if len(p.Placements) == 0 {
		return nil
	}
	return tx.Table("go_inventory_placement").Create(&p.Placements).Error
}

func floorplanAuditValue(p inventoryFloorplan) map[string]any {
	return map[string]any{"id": p.ID, "name": p.Name, "building": p.Building, "width": p.Width, "height": p.Height, "rooms": p.Rooms, "racks": p.Racks, "panels": p.Panels, "placements": p.Placements, "version": p.Version, "background_id": p.BackgroundID, "background_opacity": p.BackgroundOpacity, "symbol_scale": p.SymbolScale, "meters_per_unit": p.MetersPerUnit, "customer_shared": p.CustomerShared}
}

func floorplanSaveError(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return fiber.NewError(409, "Ein Gerät ist bereits in einem anderen Plan platziert.")
	}
	return err
}
