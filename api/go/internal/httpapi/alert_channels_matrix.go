package httpapi

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
)

// Django: alerts/channels.py (MatrixChannels, MatrixChannelDetail, MatrixChannelHistory).
// The detail view only supports PUT; there is no GET or DELETE in Django.
func (s *Server) registerAlertChannelsMatrix(app *fiber.App) {
	list := []string{fiber.MethodGet, fiber.MethodHead}
	app.Add(list, "/alerts/channels/matrix/", s.authenticate, matrixChannelPermission, s.matrixChannelList)
	app.Post("/alerts/channels/matrix/", s.authenticate, matrixChannelPermission, s.matrixChannelCreate)
	app.Put("/alerts/channels/matrix/:pk<regex(^[0-9]+$)>/", s.authenticate, matrixChannelPermission, s.matrixChannelUpdate)
	app.Add(list, "/alerts/channels/matrix/:pk<regex(^[0-9]+$)>/history/", s.authenticate, matrixHistoryPermission, s.matrixChannelHistory)
}

// CoreSettingsPerms: GET needs view, everything else (HEAD included) edit.
func matrixHistoryPermission(c fiber.Ctx) error {
	permission := "can_edit_core_settings"
	if c.Method() == fiber.MethodGet {
		permission = "can_view_core_settings"
	}
	return require(permission)(c)
}

// MatrixChannelWritePermission: writes may disclose the selected secret, so they also need keystore access.
func matrixChannelPermission(c fiber.Ctx) error {
	m := c.Method()
	write := m != fiber.MethodGet && m != fiber.MethodHead && m != fiber.MethodOptions
	if write && !principal(c).Can("can_view_global_keystore") {
		return errForbidden()
	}
	return matrixHistoryPermission(c)
}

type matrixChannelRow struct {
	ID           int64           `gorm:"column:id" json:"id"`
	Name         string          `gorm:"column:name" json:"name"`
	Homeserver   string          `gorm:"column:homeserver" json:"homeserver"`
	RoomID       string          `gorm:"column:room_id" json:"room_id"`
	TokenKey     string          `gorm:"column:token_key" json:"token_key"`
	Enabled      bool            `gorm:"column:enabled" json:"enabled"`
	Severities   json.RawMessage `gorm:"column:severities" json:"severities"`
	SendResolved bool            `gorm:"column:send_resolved" json:"send_resolved"`
}

const matrixChannelColumns = "id,name,homeserver,room_id,token_key,enabled,severities,send_resolved"

func (s *Server) matrixChannelList(c fiber.Ctx) error {
	rows := []matrixChannelRow{}
	if err := s.DB.WithContext(c.Context()).Table("alerts_matrixchannel").Select(matrixChannelColumns).Order("name").Find(&rows).Error; err != nil {
		return err
	}
	return c.JSON(rows)
}

type matrixChannelInput struct {
	Name, Homeserver, RoomID, TokenKey string
	Enabled, SendResolved              *bool
	Severities                         []string
}

func (s *Server) matrixChannelCreate(c fiber.Ctx) error {
	in, err := s.matrixChannelParse(c)
	if err != nil || in == nil {
		return err
	}
	enabled, resolved := false, true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	if in.SendResolved != nil {
		resolved = *in.SendResolved
	}
	severities, _ := json.Marshal(in.Severities)
	var id int64
	if err := s.DB.WithContext(c.Context()).Raw(`INSERT INTO alerts_matrixchannel
		(name,homeserver,room_id,token_key,enabled,severities,send_resolved) VALUES (?,?,?,?,?,?::jsonb,?) RETURNING id`,
		in.Name, in.Homeserver, in.RoomID, in.TokenKey, enabled, string(severities), resolved).Scan(&id).Error; err != nil {
		return err
	}
	return s.matrixChannelRespond(c, id, 201)
}

func (s *Server) matrixChannelUpdate(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	var current matrixChannelRow
	if err := db.Table("alerts_matrixchannel").Select(matrixChannelColumns).Where("id=?", id).Take(&current).Error; err != nil {
		return lookupError(err, "MatrixChannel")
	}
	in, err := s.matrixChannelParse(c)
	if err != nil || in == nil {
		return err
	}
	enabled, resolved := current.Enabled, current.SendResolved
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	if in.SendResolved != nil {
		resolved = *in.SendResolved
	}
	severities, _ := json.Marshal(in.Severities)
	if err := db.Exec(`UPDATE alerts_matrixchannel SET name=?,homeserver=?,room_id=?,token_key=?,enabled=?,severities=?::jsonb,send_resolved=? WHERE id=?`,
		in.Name, in.Homeserver, in.RoomID, in.TokenKey, enabled, string(severities), resolved, id).Error; err != nil {
		return err
	}
	return s.matrixChannelRespond(c, id, 200)
}

func (s *Server) matrixChannelRespond(c fiber.Ctx, id int64, status int) error {
	var row matrixChannelRow
	if err := s.DB.WithContext(c.Context()).Table("alerts_matrixchannel").Select(matrixChannelColumns).Where("id=?", id).Take(&row).Error; err != nil {
		return err
	}
	return c.Status(status).JSON(row)
}

// matrixChannelParse mirrors ChannelSerializer. On invalid input it writes the 400 itself and returns (nil, nil).
func (s *Server) matrixChannelParse(c fiber.Ctx) (*matrixChannelInput, error) {
	body, err := jsonObject(c)
	if err != nil {
		return nil, err
	}
	in := &matrixChannelInput{}
	errs := fiber.Map{}
	text := func(key string, max int, dst *string, extra func(string) []string) {
		raw, ok := body[key]
		if !ok {
			errs[key] = []string{"This field is required."}
			return
		}
		value, problems := charField(raw, max, false, false)
		if value != nil {
			*dst = *value
			if extra != nil && !(len(problems) == 0 && *value == "") {
				problems = append(problems, extra(*value)...)
			}
		}
		if len(problems) > 0 {
			errs[key] = problems
		}
	}
	text("name", 120, &in.Name, nil)
	text("homeserver", 500, &in.Homeserver, func(v string) []string {
		if !validDjangoURL(v) {
			return []string{"Enter a valid URL."}
		}
		return nil
	})
	text("room_id", 255, &in.RoomID, nil)
	text("token_key", 25, &in.TokenKey, nil)
	for key, dst := range map[string]**bool{"enabled": &in.Enabled, "send_resolved": &in.SendResolved} {
		if raw, ok := body[key]; ok {
			value, problems := booleanField(raw)
			if problems != nil {
				errs[key] = problems
			}
			*dst = &value
		}
	}
	if raw, ok := body["severities"]; !ok {
		errs["severities"] = []string{"This field is required."}
	} else if jsonType(raw) == "NoneType" {
		errs["severities"] = []string{"This field may not be null."}
	} else {
		var items []json.RawMessage
		if jsonType(raw) != "list" || json.Unmarshal(raw, &items) != nil {
			errs["severities"] = []string{fmt.Sprintf("Expected a list of items but got type \"%s\".", jsonType(raw))}
		} else if len(items) == 0 {
			errs["severities"] = []string{"This list may not be empty."}
		} else {
			childErrs := fiber.Map{}
			for i, item := range items {
				value, problems := choiceField(item, "error", "warning", "info")
				if problems != nil {
					childErrs[fmt.Sprint(i)] = problems
				}
				in.Severities = append(in.Severities, value)
			}
			if len(childErrs) > 0 {
				errs["severities"] = childErrs
			}
		}
	}
	if len(errs) > 0 {
		return nil, c.Status(400).JSON(errs)
	}
	// Serializer.validate()
	if message := validateMatrixDestination(in.Homeserver, in.RoomID); message != "" {
		return nil, c.Status(400).JSON(fiber.Map{"non_field_errors": []string{message}})
	}
	key := in.TokenKey
	if key == "" || utf8.RuneCountInString(key) > 25 || strings.IndexFunc(key, unicode.IsSpace) >= 0 || strings.Contains(key, "{") {
		return nil, c.Status(400).JSON(fiber.Map{"token_key": []string{"Name eines globalen Schlüssels, ohne Platzhalter."}})
	}
	var values []string
	if err := s.DB.WithContext(c.Context()).Table("core_globalkvstore").Where("name=?", key).Limit(2).Pluck("value", &values).Error; err != nil {
		return nil, err
	}
	if len(values) != 1 || strings.TrimSpace(values[0]) == "" {
		return nil, c.Status(400).JSON(fiber.Map{"token_key": []string{"Kein eindeutiger, gefüllter globaler Schlüssel mit diesem Namen vorhanden. Den vollständigen Bot-Token im globalen Schlüsselspeicher als Wert hinterlegen und hier nur dessen Namen eintragen."}})
	}
	return in, nil
}

// Port of matrix_transport.validate_destination (Python urlsplit semantics).
func validateMatrixDestination(homeserver, room string) string {
	u, err := url.Parse(homeserver)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(u.Path != "" && u.Path != "/") {
		return "Homeserver muss eine HTTPS-Adresse ohne Pfad oder Zugangsdaten sein."
	}
	name, server, ok := strings.Cut(strings.TrimPrefix(room, "!"), ":")
	bad := func(s string) bool {
		return s == "" || strings.ContainsRune(s, '/') || strings.IndexFunc(s, unicode.IsSpace) >= 0
	}
	if !strings.HasPrefix(room, "!") || !ok || bad(name) || strings.ContainsRune(name, ':') || bad(server) {
		return "Eine Matrix-Raum-ID (!…:server) ist erforderlich."
	}
	return ""
}

var djangoURL = func() *regexp.Regexp {
	octet := `(?:0|25[0-5]|2[0-4][0-9]|1[0-9]?[0-9]?|[1-9][0-9]?)`
	label := `[a-z0-9\x{a1}-\x{ffff}](?:[a-z0-9\x{a1}-\x{ffff}-]{0,61}[a-z0-9\x{a1}-\x{ffff}])?`
	tld := `(?:[a-z\x{a1}-\x{ffff}](?:[a-z\x{a1}-\x{ffff}-]{0,61}[a-z\x{a1}-\x{ffff}])|xn--[a-z0-9]{1,59})`
	host := `(?:` + octet + `(?:\.` + octet + `){3}|\[[0-9a-f:.]+\]|` + label + `(?:\.` + label + `)*\.` + tld + `\.?|localhost)`
	return regexp.MustCompile(`(?i)^(?:http|https|ftp|ftps)://(?:[^\s:@/]+(?::[^\s:@/]*)?@)?` + host + `(?::[0-9]{1,5})?(?:[/?#][^\s]*)?$`)
}()

// ponytail: approximates Django's URLValidator; exotic IPv6 forms may differ.
func validDjangoURL(v string) bool {
	return len(v) <= 2048 && !strings.ContainsAny(v, "\t\r\n") && djangoURL.MatchString(v)
}

type matrixDeliveryRow struct {
	ID        int64      `gorm:"column:id" json:"id"`
	AlertID   int64      `gorm:"column:alert_id" json:"alert_id"`
	Event     string     `gorm:"column:event" json:"event"`
	SentAt    *time.Time `gorm:"column:sent_at" json:"-"`
	LastError string     `gorm:"column:last_error" json:"last_error"`
}

func (s *Server) matrixChannelHistory(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	var exists int64
	if err := db.Table("alerts_matrixchannel").Where("id=?", id).Count(&exists).Error; err != nil {
		return err
	}
	if exists == 0 {
		return fiber.NewError(404, "No MatrixChannel matches the given query.")
	}
	var rows []matrixDeliveryRow
	if err := db.Table("alerts_matrixdelivery").Select("id,alert_id,event,sent_at,last_error").
		Where("channel_id=?", id).Order("id DESC").Limit(30).Find(&rows).Error; err != nil {
		return err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		out = append(out, map[string]any{"id": r.ID, "alert_id": r.AlertID, "event": r.Event, "sent_at": datetime(r.SentAt), "last_error": r.LastError})
	}
	return c.JSON(out)
}
