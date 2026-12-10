package httpapi

import (
	"math"
	"strings"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
)

func validateFloorplanRacks(p *inventoryFloorplan, rooms map[string]floorplanRoom) error {
	bad := func(message string) error { return fiber.NewError(400, message) }
	if len(p.Racks) > 100 {
		return bad("A plan supports at most 100 racks.")
	}
	racks := map[string]floorplanRack{}
	for i := range p.Racks {
		r := &p.Racks[i]
		r.Name = strings.TrimSpace(r.Name)
		if !floorplanRoomID.MatchString(r.ID) || r.Name == "" || utf8.RuneCountInString(r.Name) > 120 || strings.ContainsRune(r.Name, 0) {
			return bad("Each rack requires a valid ID and name.")
		}
		if _, exists := racks[r.ID]; exists {
			return bad("Duplicate rack ID.")
		}
		if r.Units < 1 || r.Units > 60 {
			return bad("Rack capacity must be between 1 and 60 U.")
		}
		room, ok := rooms[r.RoomID]
		if !ok || math.IsNaN(r.X) || math.IsNaN(r.Y) || math.IsInf(r.X, 0) || math.IsInf(r.Y, 0) || !floorplanContains(roomVertices(room), floorplanPoint{r.X, r.Y}) {
			return bad("Racks must be inside their selected room.")
		}
		racks[r.ID] = *r
	}
	occupied := map[string]map[int]bool{}
	for i := range p.Placements {
		a := &p.Placements[i]
		if a.RackID == "" {
			if a.UStart != 0 || a.UHeight != 0 {
				return bad("Unassigned devices must not reserve rack units.")
			}
			continue
		}
		r, ok := racks[a.RackID]
		if !ok || a.RoomID != r.RoomID {
			return bad("Device rack and room must match an existing rack.")
		}
		if a.UStart < 1 || a.UStart > r.Units || a.UHeight < 1 || a.UHeight > r.Units || a.UStart+a.UHeight-1 > r.Units {
			return bad("Device rack units exceed the cabinet capacity.")
		}
		if occupied[r.ID] == nil {
			occupied[r.ID] = map[int]bool{}
		}
		for u := a.UStart; u < a.UStart+a.UHeight; u++ {
			if occupied[r.ID][u] {
				return bad("Rack units must not overlap.")
			}
			occupied[r.ID][u] = true
		}
		a.X, a.Y = r.X, r.Y
	}
	if p.Racks == nil {
		p.Racks = []floorplanRack{}
	}
	return validateFloorplanPanels(p, racks)
}

// panelKinds maps a panel kind to the socket kind it serves.
var panelKinds = map[string]string{"patch": "network_socket", "power": "power_socket"}

// validateFloorplanPanels checks panels and that every socket names an existing
// panel of its kind and a port no other socket uses.
func validateFloorplanPanels(p *inventoryFloorplan, racks map[string]floorplanRack) error {
	bad := func(message string) error { return fiber.NewError(400, message) }
	if len(p.Panels) > 200 {
		return bad("A plan supports at most 200 panels.")
	}
	panels := map[string]floorplanPanel{}
	for i := range p.Panels {
		panel := &p.Panels[i]
		panel.Name = strings.TrimSpace(panel.Name)
		if !floorplanRoomID.MatchString(panel.ID) || panel.Name == "" || utf8.RuneCountInString(panel.Name) > 120 || strings.ContainsRune(panel.Name, 0) {
			return bad("Each panel requires a valid ID and name.")
		}
		if _, exists := panels[panel.ID]; exists {
			return bad("Duplicate panel ID.")
		}
		if panelKinds[panel.Kind] == "" {
			return bad("Unsupported panel kind.")
		}
		if panel.Ports < 1 || panel.Ports > 96 {
			return bad("A panel has between 1 and 96 ports.")
		}
		if _, ok := racks[panel.RackID]; panel.RackID != "" && !ok {
			return bad("Panel rack does not exist.")
		}
		panels[panel.ID] = *panel
	}
	used := map[string]map[int]bool{}
	for _, room := range p.Rooms {
		for _, f := range room.Fixtures {
			if f.PanelID == "" {
				if f.Port != 0 {
					return bad("A socket port requires a panel.")
				}
				continue
			}
			panel, ok := panels[f.PanelID]
			if !ok || panelKinds[panel.Kind] != f.Kind {
				return bad("Socket panel must exist and match the socket kind.")
			}
			if f.Port == 0 {
				continue
			}
			if f.Port < 1 || f.Port > panel.Ports {
				return bad("Socket port exceeds the panel.")
			}
			if used[panel.ID] == nil {
				used[panel.ID] = map[int]bool{}
			}
			if used[panel.ID][f.Port] {
				return bad("Each panel port may serve only one socket.")
			}
			used[panel.ID][f.Port] = true
		}
	}
	if p.Panels == nil {
		p.Panels = []floorplanPanel{}
	}
	return nil
}
