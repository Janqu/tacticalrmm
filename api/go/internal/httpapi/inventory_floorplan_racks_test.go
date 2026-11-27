package httpapi

import (
	"math"
	"testing"
)

func rackFloorplan() inventoryFloorplan {
	p := validFloorplan()
	p.Racks = []floorplanRack{{ID: "rack1", Name: "Cabinet A", Units: 42, RoomID: "r1", X: 60, Y: 60}}
	p.Placements[0].RackID = "rack1"
	p.Placements[0].UStart = 1
	p.Placements[0].UHeight = 2
	return p
}

func TestFloorplanRacks(t *testing.T) {
	p := rackFloorplan()
	if err := validateFloorplan(&p); err != nil {
		t.Fatal(err)
	}
	if p.Placements[0].X != 60 || p.Placements[0].Y != 60 {
		t.Fatal("rack location not canonicalized")
	}
	p.Placements = append(p.Placements, floorplanPlacement{AssetID: 2, RoomID: "r1", RackID: "rack1", UStart: 3, UHeight: 40})
	if err := validateFloorplan(&p); err != nil {
		t.Fatalf("adjacent devices filling cabinet: %v", err)
	}
	cases := []struct {
		name   string
		change func(*inventoryFloorplan)
	}{
		{"duplicate rack", func(p *inventoryFloorplan) { p.Racks = append(p.Racks, p.Racks[0]) }},
		{"too many racks", func(p *inventoryFloorplan) { p.Racks = make([]floorplanRack, 101) }},
		{"empty rack name", func(p *inventoryFloorplan) { p.Racks[0].Name = " " }},
		{"zero capacity", func(p *inventoryFloorplan) { p.Racks[0].Units = 0 }},
		{"excess capacity", func(p *inventoryFloorplan) { p.Racks[0].Units = 61 }},
		{"missing room", func(p *inventoryFloorplan) { p.Racks[0].RoomID = "absent" }},
		{"outside room", func(p *inventoryFloorplan) { p.Racks[0].X = 500 }},
		{"nonfinite", func(p *inventoryFloorplan) { p.Racks[0].X = math.NaN() }},
		{"unknown rack", func(p *inventoryFloorplan) { p.Placements[0].RackID = "absent" }},
		{"wrong room", func(p *inventoryFloorplan) { p.Placements[0].RoomID = "" }},
		{"zero start", func(p *inventoryFloorplan) { p.Placements[0].UStart = 0 }},
		{"zero height", func(p *inventoryFloorplan) { p.Placements[0].UHeight = 0 }},
		{"overflow", func(p *inventoryFloorplan) { p.Placements[0].UStart = 42 }},
		{"overlap", func(p *inventoryFloorplan) {
			a := p.Placements[0]
			a.AssetID = 2
			a.UStart = 2
			p.Placements = append(p.Placements, a)
		}},
		{"unassigned U", func(p *inventoryFloorplan) { p.Placements[0].RackID = "" }},
		{"remove occupied rack", func(p *inventoryFloorplan) { p.Racks = nil }},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			p := rackFloorplan()
			tt.change(&p)
			if validateFloorplan(&p) == nil {
				t.Fatal("invalid rack accepted")
			}
		})
	}
	p = rackFloorplan()
	p.Placements[0].RackID = ""
	p.Placements[0].UStart = 0
	p.Placements[0].UHeight = 0
	p.Racks = nil
	if err := validateFloorplan(&p); err != nil {
		t.Fatalf("explicit rack removal/unassignment: %v", err)
	}
}
