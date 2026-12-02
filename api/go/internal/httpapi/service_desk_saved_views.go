package httpapi

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
)

type ticketViewFilters struct {
	Site     string `json:"site"`
	Status   string `json:"status"`
	Priority string `json:"priority"`
	Channel  string `json:"channel"`
	Team     string `json:"team"`
	Tag      string `json:"tag"`
	Search   string `json:"search"`
	Sort     string `json:"sort"`
	View     string `json:"view"`
}
type namedTicketView struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Version int64             `json:"version"`
	Filters ticketViewFilters `json:"filters"`
}
type accountTicketViews struct {
	Version int64             `json:"version"`
	Views   []namedTicketView `json:"views"`
}

func ticketViewEnum(value string, allowed ...string) bool { return slices.Contains(allowed, value) }

var ticketViewID = regexp.MustCompile(`^[-a-zA-Z0-9]{1,64}$`)

func validateAccountTicketViews(input *accountTicketViews) error {
	invalid := func() error { return fiber.NewError(400, "Ungültige Ticketansichten.") }
	if input.Version < 0 || input.Version >= 9007199254740991 || input.Views == nil || len(input.Views) > 20 {
		return invalid()
	}
	ids, names := map[string]bool{}, map[string]bool{}
	for i := range input.Views {
		v := &input.Views[i]
		v.Name = strings.TrimSpace(v.Name)
		name := strings.ToLower(v.Name)
		if !ticketViewID.MatchString(v.ID) || v.Version < 1 || v.Version >= 9007199254740991 || v.Name == "" || utf8.RuneCountInString(v.Name) > 60 || strings.IndexFunc(v.Name, unicode.IsControl) >= 0 || ids[v.ID] || names[name] {
			return invalid()
		}
		ids[v.ID], names[name] = true, true
		f := v.Filters
		if !ticketViewEnum(f.Status, "", "open", "progress", "waiting", "closed") || !ticketViewEnum(f.Priority, "", "low", "normal", "high", "urgent") || !ticketViewEnum(f.Channel, "", "email", "whatsapp", "meta", "twilio", "telegram", "portal", "internal") || !ticketViewEnum(f.Sort, "updated", "priority", "due") || !ticketViewEnum(f.View, "active", "all", "mine", "unassigned", "overdue", "sla_breached", "closed") {
			return invalid()
		}
		if f.Site != "" {
			id, e := strconv.ParseInt(f.Site, 10, 64)
			if e != nil || id < 1 || id > 9007199254740991 || strconv.FormatInt(id, 10) != f.Site {
				return invalid()
			}
		}
		for _, field := range []struct {
			value string
			max   int
		}{{f.Team, 80}, {f.Tag, 40}, {f.Search, 200}} {
			if utf8.RuneCountInString(field.value) > field.max || strings.ContainsRune(field.value, 0) {
				return invalid()
			}
		}
	}
	return nil
}
func (s *Server) serviceSavedViews(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	owner := principal(c).User.ID
	if owner <= 0 {
		return errForbidden()
	}
	if c.Method() == "GET" {
		result := accountTicketViews{Views: []namedTicketView{}}
		var raw []byte
		e := s.DB.WithContext(c.Context()).Raw("SELECT version,views FROM go_service_saved_views WHERE user_id=?", owner).Row().Scan(&result.Version, &raw)
		if errors.Is(e, sql.ErrNoRows) {
			return c.JSON(result)
		}
		if e != nil {
			return e
		}
		if e = json.Unmarshal(raw, &result.Views); e != nil {
			return e
		}
		return c.JSON(result)
	}
	if len(c.Body()) > 65536 {
		return fiber.NewError(413, "Ticketansichten sind zu groß.")
	}
	var input accountTicketViews
	decoder := json.NewDecoder(bytes.NewReader(c.Body()))
	decoder.DisallowUnknownFields()
	if e := decoder.Decode(&input); e != nil {
		return fiber.NewError(400, "Ungültige Ticketansichten.")
	}
	if e := decoder.Decode(new(any)); e != io.EOF {
		return fiber.NewError(400, "Ungültige Ticketansichten.")
	}
	if e := validateAccountTicketViews(&input); e != nil {
		return e
	}
	raw, e := json.Marshal(input.Views)
	if e != nil {
		return e
	}
	var version int64
	// One atomic statement protects even the first write from concurrent browsers.
	e = s.DB.WithContext(c.Context()).Raw(`INSERT INTO go_service_saved_views(user_id,version,views)
 SELECT ?,1,?::jsonb WHERE ?=0
 ON CONFLICT(user_id) DO UPDATE SET version=go_service_saved_views.version+1,views=EXCLUDED.views,updated_at=now()
 WHERE go_service_saved_views.version=? RETURNING version`, owner, string(raw), input.Version, input.Version).Row().Scan(&version)
	// Existing rows need an UPDATE when the expected version is nonzero.
	if input.Version > 0 && errors.Is(e, sql.ErrNoRows) {
		e = s.DB.WithContext(c.Context()).Raw(`UPDATE go_service_saved_views SET version=version+1,views=?::jsonb,updated_at=now() WHERE user_id=? AND version=? RETURNING version`, string(raw), owner, input.Version).Row().Scan(&version)
	}
	if errors.Is(e, sql.ErrNoRows) {
		return fiber.NewError(409, "Ansichten wurden auf einem anderen Gerät geändert. Bitte Ansichten neu laden; Ihre Eingaben bleiben erhalten.")
	}
	if e != nil {
		return e
	}
	input.Version = version
	return c.JSON(input)
}
