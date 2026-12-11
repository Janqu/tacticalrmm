package httpapi

import (
	"github.com/gofiber/fiber/v3"
	"math"
	"strings"
	"unicode/utf8"
)

func roomVertices(r floorplanRoom) []floorplanPoint {
	if len(r.Vertices) > 0 {
		return r.Vertices
	}
	return []floorplanPoint{{r.X, r.Y}, {r.X + r.Width, r.Y}, {r.X + r.Width, r.Y + r.Height}, {r.X, r.Y + r.Height}}
}

func floorplanCross(a, b, c floorplanPoint) float64 {
	return (b.X-a.X)*(c.Y-a.Y) - (b.Y-a.Y)*(c.X-a.X)
}

func floorplanOnSegment(a, b, p floorplanPoint) bool {
	return math.Abs(floorplanCross(a, b, p)) <= 1e-8 && p.X >= math.Min(a.X, b.X)-1e-8 && p.X <= math.Max(a.X, b.X)+1e-8 && p.Y >= math.Min(a.Y, b.Y)-1e-8 && p.Y <= math.Max(a.Y, b.Y)+1e-8
}

func floorplanSegmentsIntersect(a, b, c, d floorplanPoint) bool {
	abc, abd, cda, cdb := floorplanCross(a, b, c), floorplanCross(a, b, d), floorplanCross(c, d, a), floorplanCross(c, d, b)
	return (abc > 0 && abd < 0 || abc < 0 && abd > 0) && (cda > 0 && cdb < 0 || cda < 0 && cdb > 0) || floorplanOnSegment(a, b, c) || floorplanOnSegment(a, b, d) || floorplanOnSegment(c, d, a) || floorplanOnSegment(c, d, b)
}

func floorplanContains(vertices []floorplanPoint, p floorplanPoint) bool {
	inside := false
	for i, a := range vertices {
		b := vertices[(i+1)%len(vertices)]
		if floorplanOnSegment(a, b, p) {
			return true
		}
		if (a.Y > p.Y) != (b.Y > p.Y) && p.X < (b.X-a.X)*(p.Y-a.Y)/(b.Y-a.Y)+a.X {
			inside = !inside
		}
	}
	return inside
}

var floorplanFixtureKinds = map[string]bool{"network_socket": true, "power_socket": true, "smoke_detector": true, "fire_alarm": true, "fire_extinguisher": true, "emergency_exit": true, "first_aid": true, "aed": true, "camera": true, "access_point": true, "other": true}

func validateRoomGeometry(r *floorplanRoom, width, height float64) error {
	bad := func(message string) error { return fiber.NewError(400, message) }
	finite := func(n float64) bool { return !math.IsNaN(n) && !math.IsInf(n, 0) }
	if len(r.Vertices) > 0 {
		if len(r.Vertices) < 3 || len(r.Vertices) > 32 {
			return bad("Room polygons require 3 to 32 vertices.")
		}
		minX, minY, maxX, maxY := width, height, 0.0, 0.0
		for _, p := range r.Vertices {
			if !finite(p.X) || !finite(p.Y) || p.X < 0 || p.Y < 0 || p.X > width || p.Y > height {
				return bad("Room vertices must fit inside the plan.")
			}
			minX, minY, maxX, maxY = math.Min(minX, p.X), math.Min(minY, p.Y), math.Max(maxX, p.X), math.Max(maxY, p.Y)
		}
		area := 0.0
		for i, a := range r.Vertices {
			b := r.Vertices[(i+1)%len(r.Vertices)]
			if math.Hypot(a.X-b.X, a.Y-b.Y) < 1e-6 {
				return bad("Room walls must have positive length.")
			}
			area += a.X*b.Y - b.X*a.Y
			prev := r.Vertices[(i+len(r.Vertices)-1)%len(r.Vertices)]
			if math.Abs(floorplanCross(prev, a, b)) <= 1e-8 && (prev.X-a.X)*(b.X-a.X)+(prev.Y-a.Y)*(b.Y-a.Y) > 0 {
				return bad("Room walls cannot overlap.")
			}
			for j := i + 1; j < len(r.Vertices); j++ {
				if j == i+1 || i == 0 && j == len(r.Vertices)-1 {
					continue
				}
				if floorplanSegmentsIntersect(a, b, r.Vertices[j], r.Vertices[(j+1)%len(r.Vertices)]) {
					return bad("Room polygons must not intersect themselves.")
				}
			}
		}
		if math.Abs(area) < 1e-6 {
			return bad("Rooms must have positive area.")
		}
		r.X, r.Y, r.Width, r.Height = minX, minY, maxX-minX, maxY-minY
	}
	if len(r.Openings) > 64 {
		return bad("A room supports at most 64 doors and windows.")
	}
	vertices := roomVertices(*r)
	ids := map[string]bool{}
	for i := range r.Openings {
		o := &r.Openings[i]
		if !floorplanRoomID.MatchString(o.ID) || ids[o.ID] || o.Kind != "door" && o.Kind != "window" {
			return bad("Doors and windows require unique IDs and a supported kind.")
		}
		// Unknown or missing door direction falls back to the default (hinge at start, opens inwards).
		if o.Kind != "door" || o.Hinge != "end" {
			o.Hinge = ""
		}
		if o.Kind != "door" || o.Swing != "out" {
			o.Swing = ""
		}
		ids[o.ID] = true
		if o.WallIndex < 0 || o.WallIndex >= len(vertices) || !finite(o.Offset) || !finite(o.Width) || o.Offset < 0 || o.Offset > 1 || o.Width <= 0 {
			return bad("Invalid door or window dimensions.")
		}
		a, b := vertices[o.WallIndex], vertices[(o.WallIndex+1)%len(vertices)]
		length := math.Hypot(b.X-a.X, b.Y-a.Y)
		if !finite(length) || o.Offset*length+o.Width > length+1e-8 {
			return bad("Doors and windows must fit on their wall.")
		}
		for _, previous := range r.Openings[:i] {
			if previous.WallIndex == o.WallIndex && o.Offset*length < previous.Offset*length+previous.Width-1e-8 && previous.Offset*length < o.Offset*length+o.Width-1e-8 {
				return bad("Doors and windows on a wall must not overlap.")
			}
		}
	}
	if len(r.Fixtures) > 128 {
		return bad("A room supports at most 128 sockets.")
	}
	fixtureIDs := map[string]bool{}
	for i := range r.Fixtures {
		f := &r.Fixtures[i]
		f.Label = strings.TrimSpace(f.Label)
		f.SSID = strings.TrimSpace(f.SSID)
		if !floorplanRoomID.MatchString(f.ID) || fixtureIDs[f.ID] || !floorplanFixtureKinds[f.Kind] {
			return bad("Sockets require unique IDs and a supported kind.")
		}
		fixtureIDs[f.ID] = true
		if utf8.RuneCountInString(f.Label) > 120 || strings.ContainsRune(f.Label, 0) {
			return bad("Socket labels must not exceed 120 characters.")
		}
		if f.Kind == "other" && f.Label == "" {
			return bad("Sonstige Marker brauchen eine Bezeichnung.")
		}
		if f.Kind != "access_point" && (f.AssetID != 0 || f.Radius != 0 || f.SSID != "") {
			return bad("Gerät, Reichweite und SSID gibt es nur bei WLAN Access Points.")
		}
		if f.AssetID < 0 || !finite(f.Radius) || f.Radius < 0 || f.Radius > 10000 || utf8.RuneCountInString(f.SSID) > 64 || strings.ContainsRune(f.SSID, 0) {
			return bad("Ungültige Access-Point-Angaben (Reichweite bis 10000 Planeinheiten, SSID bis 64 Zeichen).")
		}
		if !finite(f.X) || !finite(f.Y) || f.X < 0 || f.Y < 0 || f.X > width || f.Y > height || !floorplanContains(vertices, floorplanPoint{f.X, f.Y}) {
			return bad("Sockets must be inside their room.")
		}
	}
	return nil
}
