package httpapi

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestFloorplanSocketFixtures(t *testing.T) {
	valid := func() inventoryFloorplan {
		p := polygonFloorplan()
		p.Rooms[0].Fixtures = []floorplanFixture{{ID: "network1", Kind: "network_socket", Label: "D-101", X: 10, Y: 50}, {ID: "power1", Kind: "power_socket", Label: "P-1", X: 50, Y: 50}}
		return p
	}
	p := valid()
	if err := validateFloorplan(&p); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var roundtrip inventoryFloorplan
	if err := json.Unmarshal(raw, &roundtrip); err != nil {
		t.Fatal(err)
	}
	if len(roundtrip.Rooms[0].Fixtures) != 2 || roundtrip.Rooms[0].Fixtures[0].Label != "D-101" {
		t.Fatal("socket JSON roundtrip failed")
	}
	cases := []struct {
		name   string
		change func(*inventoryFloorplan)
	}{
		{"duplicate", func(p *inventoryFloorplan) { p.Rooms[0].Fixtures[1].ID = "network1" }},
		{"unsupported", func(p *inventoryFloorplan) { p.Rooms[0].Fixtures[0].Kind = "door" }},
		{"invalid id", func(p *inventoryFloorplan) { p.Rooms[0].Fixtures[0].ID = "<svg>" }},
		{"outside polygon", func(p *inventoryFloorplan) { p.Rooms[0].Fixtures[0].X = 200; p.Rooms[0].Fixtures[0].Y = 150 }},
		{"outside plan", func(p *inventoryFloorplan) { p.Rooms[0].Fixtures[0].X = -1 }},
		{"nonfinite", func(p *inventoryFloorplan) { p.Rooms[0].Fixtures[0].Y = math.NaN() }},
		{"long label", func(p *inventoryFloorplan) { p.Rooms[0].Fixtures[0].Label = strings.Repeat("a", 121) }},
		{"nul label", func(p *inventoryFloorplan) { p.Rooms[0].Fixtures[0].Label = "a\x00b" }},
		{"too many", func(p *inventoryFloorplan) { p.Rooms[0].Fixtures = make([]floorplanFixture, 129) }},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			p := valid()
			tt.change(&p)
			if validateFloorplan(&p) == nil {
				t.Fatal("invalid socket accepted")
			}
		})
	}
	p = validFloorplan()
	if err := validateFloorplan(&p); err != nil {
		t.Fatalf("old rectangle without sockets: %v", err)
	}
	p.Rooms[0].Fixtures = []floorplanFixture{{ID: "p", Kind: "power_socket", X: 10, Y: 10}}
	if err := validateFloorplan(&p); err != nil {
		t.Fatalf("rectangle corner socket: %v", err)
	}
}

func polygonFloorplan() inventoryFloorplan {
	p := validFloorplan()
	p.Rooms[0].Vertices = []floorplanPoint{{10, 10}, {300, 10}, {300, 100}, {100, 100}, {100, 200}, {10, 200}}
	p.Rooms[0].Openings = []floorplanOpening{{ID: "door1", Kind: "door", WallIndex: 0, Offset: 0.1, Width: 40}, {ID: "window1", Kind: "window", WallIndex: 0, Offset: 0.5, Width: 70}}
	return p
}

func TestFloorplanPolygonValidation(t *testing.T) {
	p := polygonFloorplan()
	if err := validateFloorplan(&p); err != nil {
		t.Fatal(err)
	}
	if p.Rooms[0].Width != 290 || p.Rooms[0].Height != 190 {
		t.Fatal("polygon bounds not derived")
	}
	for _, point := range []floorplanPoint{{10, 10}, {100, 150}, {50, 50}} {
		if !floorplanContains(p.Rooms[0].Vertices, point) {
			t.Fatalf("boundary/interior excluded: %v", point)
		}
	}
	if floorplanContains(p.Rooms[0].Vertices, floorplanPoint{200, 150}) {
		t.Fatal("concave cutout counted as room")
	}
	cases := []struct {
		name   string
		change func(*inventoryFloorplan)
	}{
		{"too few vertices", func(p *inventoryFloorplan) { p.Rooms[0].Vertices = p.Rooms[0].Vertices[:2] }},
		{"too many vertices", func(p *inventoryFloorplan) { p.Rooms[0].Vertices = make([]floorplanPoint, 33) }},
		{"nonfinite vertex", func(p *inventoryFloorplan) { p.Rooms[0].Vertices[0].X = math.Inf(1) }},
		{"out of bounds", func(p *inventoryFloorplan) { p.Rooms[0].Vertices[0].X = -1 }},
		{"zero length", func(p *inventoryFloorplan) { p.Rooms[0].Vertices[1] = p.Rooms[0].Vertices[0] }},
		{"crossing", func(p *inventoryFloorplan) {
			p.Rooms[0].Vertices = []floorplanPoint{{10, 10}, {100, 100}, {10, 100}, {100, 10}}
		}},
		{"zero area", func(p *inventoryFloorplan) { p.Rooms[0].Vertices = []floorplanPoint{{10, 10}, {20, 20}, {30, 30}} }},
		{"backtracking", func(p *inventoryFloorplan) {
			p.Rooms[0].Vertices = []floorplanPoint{{10, 10}, {100, 10}, {50, 10}, {50, 100}, {10, 100}}
		}},
		{"touching nonadjacent edges", func(p *inventoryFloorplan) {
			p.Rooms[0].Vertices = []floorplanPoint{{10, 10}, {100, 10}, {50, 50}, {100, 100}, {10, 100}, {50, 50}}
		}},
		{"device in concave cutout", func(p *inventoryFloorplan) { p.Placements[0].X = 200; p.Placements[0].Y = 150 }},
		{"unknown opening kind", func(p *inventoryFloorplan) { p.Rooms[0].Openings[0].Kind = "svg" }},
		{"duplicate opening id", func(p *inventoryFloorplan) { p.Rooms[0].Openings[1].ID = "door1" }},
		{"negative wall", func(p *inventoryFloorplan) { p.Rooms[0].Openings[0].WallIndex = -1 }},
		{"unknown wall", func(p *inventoryFloorplan) { p.Rooms[0].Openings[0].WallIndex = 6 }},
		{"negative offset", func(p *inventoryFloorplan) { p.Rooms[0].Openings[0].Offset = -0.1 }},
		{"overflow opening", func(p *inventoryFloorplan) { p.Rooms[0].Openings[0].Width = 500 }},
		{"zero width", func(p *inventoryFloorplan) { p.Rooms[0].Openings[0].Width = 0 }},
		{"nonfinite width", func(p *inventoryFloorplan) { p.Rooms[0].Openings[0].Width = math.NaN() }},
		{"overlap", func(p *inventoryFloorplan) { p.Rooms[0].Openings[1].Offset = 0.1 }},
		{"too many openings", func(p *inventoryFloorplan) { p.Rooms[0].Openings = make([]floorplanOpening, 65) }},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			p := polygonFloorplan()
			tt.change(&p)
			if validateFloorplan(&p) == nil {
				t.Fatal("invalid geometry accepted")
			}
		})
	}
}

func TestFloorplanRectangleOpeningsAndWinding(t *testing.T) {
	p := validFloorplan()
	p.Rooms[0].Openings = []floorplanOpening{{ID: "door", Kind: "door", WallIndex: 3, Offset: 0, Width: 200}}
	if err := validateFloorplan(&p); err != nil {
		t.Fatal(err)
	}
	p = polygonFloorplan()
	p.Rooms[0].Openings = nil
	vertices := p.Rooms[0].Vertices
	for i, j := 0, len(vertices)-1; i < j; i, j = i+1, j-1 {
		vertices[i], vertices[j] = vertices[j], vertices[i]
	}
	if err := validateFloorplan(&p); err != nil {
		t.Fatalf("clockwise polygon: %v", err)
	}
}

func TestFloorplanSocketPanels(t *testing.T) {
	valid := func() inventoryFloorplan {
		p := polygonFloorplan()
		p.Panels = []floorplanPanel{{ID: "pp1", Name: " PP-01 ", Kind: "patch", Ports: 24}, {ID: "uv1", Name: "UV EG", Kind: "power", Ports: 12}}
		p.Rooms[0].Fixtures = []floorplanFixture{
			{ID: "network1", Kind: "network_socket", X: 10, Y: 50, PanelID: "pp1", Port: 1},
			{ID: "network2", Kind: "network_socket", X: 20, Y: 50, PanelID: "pp1", Port: 24},
			{ID: "network3", Kind: "network_socket", X: 30, Y: 50, PanelID: "pp1"},
			{ID: "power1", Kind: "power_socket", X: 50, Y: 50, PanelID: "uv1", Port: 3},
			{ID: "power2", Kind: "power_socket", X: 60, Y: 50},
		}
		return p
	}
	p := valid()
	if err := validateFloorplan(&p); err != nil {
		t.Fatal(err)
	}
	if p.Panels[0].Name != "PP-01" {
		t.Fatalf("panel name not trimmed: %q", p.Panels[0].Name)
	}
	cases := []struct {
		name   string
		change func(*inventoryFloorplan)
	}{
		{"port taken twice", func(p *inventoryFloorplan) { p.Rooms[0].Fixtures[1].Port = 1 }},
		{"port beyond panel", func(p *inventoryFloorplan) { p.Rooms[0].Fixtures[1].Port = 25 }},
		{"negative port", func(p *inventoryFloorplan) { p.Rooms[0].Fixtures[1].Port = -1 }},
		{"unknown panel", func(p *inventoryFloorplan) { p.Rooms[0].Fixtures[0].PanelID = "missing" }},
		{"network on power board", func(p *inventoryFloorplan) { p.Rooms[0].Fixtures[0].PanelID = "uv1" }},
		{"power on patch panel", func(p *inventoryFloorplan) { p.Rooms[0].Fixtures[3].PanelID = "pp1" }},
		{"port without panel", func(p *inventoryFloorplan) { p.Rooms[0].Fixtures[4].Port = 2 }},
		{"duplicate panel", func(p *inventoryFloorplan) { p.Panels[1].ID = "pp1" }},
		{"empty panel name", func(p *inventoryFloorplan) { p.Panels[0].Name = " " }},
		{"unknown panel kind", func(p *inventoryFloorplan) { p.Panels[0].Kind = "fiber" }},
		{"too many ports", func(p *inventoryFloorplan) { p.Panels[0].Ports = 97 }},
		{"no ports", func(p *inventoryFloorplan) { p.Panels[0].Ports = 0 }},
		{"unknown rack", func(p *inventoryFloorplan) { p.Panels[0].RackID = "rack9" }},
	}
	for _, tc := range cases {
		p := valid()
		tc.change(&p)
		if err := validateFloorplan(&p); err == nil {
			t.Errorf("%s: expected rejection", tc.name)
		}
	}
	// Same port number on two different panels is fine.
	p = valid()
	p.Panels = append(p.Panels, floorplanPanel{ID: "pp2", Name: "PP-02", Kind: "patch", Ports: 24})
	p.Rooms[0].Fixtures[2].PanelID, p.Rooms[0].Fixtures[2].Port = "pp2", 1
	if err := validateFloorplan(&p); err != nil {
		t.Fatal(err)
	}
}
