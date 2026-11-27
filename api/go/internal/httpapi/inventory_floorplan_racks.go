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
	return nil
}
