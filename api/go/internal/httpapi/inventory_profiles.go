package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (s *Server) registerInventoryProfiles(app *fiber.App) {
	path := "/qdt_inventory/profiles/:pk<regex(^[0-9]+$)>/"
	app.Post("/qdt_inventory/profiles/", s.authenticate, inventoryWritePermission, s.inventoryWriteProfile)
	app.Add([]string{fiber.MethodPut, fiber.MethodPatch}, path, s.authenticate, inventoryWritePermission, s.inventoryWriteProfile)
	app.Add([]string{fiber.MethodGet, fiber.MethodHead}, path, s.authenticate, inventoryReadPermission, s.inventoryProfileDetail)
	app.Delete(path, s.authenticate, inventoryWritePermission, func(c fiber.Ctx) error { return fiber.NewError(405, `Method "DELETE" not allowed.`) })
}

func inventoryVisibleProfiles(db *gorm.DB, c fiber.Ctx) *gorm.DB {
	sites := clientSiteScope(db.Table("clients_site x"), c, false, false).Select("x.client_id")
	return db.Table("qdt_inventory_deviceprofile").Where("client_id IN (?)", sites)
}

func (s *Server) inventoryProfileDetail(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	var profile inventoryProfile
	err = inventoryVisibleProfiles(s.DB.WithContext(c.Context()), c).Where("id=?", id).Take(&profile).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return fiber.NewError(404, "No DeviceProfile matches the given query.")
	}
	if err != nil {
		return err
	}
	return c.JSON(profile)
}

func inventoryProfileValues(input map[string]json.RawMessage, full bool) (map[string]any, validationError) {
	values, problems := map[string]any{}, validationError{}
	for key, limit := range map[string]int{"name": 120, "manufacturer": 120, "model_name": 120, "documentation_url": 1000, "notes": 20000} {
		raw, present := input[key]
		if !present {
			if full && key == "name" {
				problems[key] = []string{"This field is required."}
			}
			continue
		}
		value, errs := charField(raw, limit, false, key != "name")
		if len(errs) > 0 {
			problems[key] = errs
			continue
		}
		if key == "documentation_url" && *value != "" && !inventoryProfileURL(*value) {
			problems[key] = []string{"Enter a valid URL."}
			continue
		}
		values[key] = *value
	}
	if raw, present := input["category"]; present {
		value, errs := choiceField(raw, "computer", "server", "printer", "network", "ups", "nas", "display", "phone", "projector", "rack", "cable", "power_supply", "other")
		if len(errs) > 0 {
			problems["category"] = errs
		} else {
			values["category"] = value
		}
	}
	if raw, present := input["client"]; present {
		value, errs := relatedID(raw)
		if len(errs) > 0 {
			problems["client"] = errs
		} else {
			values["client_id"] = value
		}
	} else if full {
		problems["client"] = []string{"This field is required."}
	}
	if raw, present := input["expected_version"]; present {
		value, errs := positiveIntegerField(raw)
		if len(errs) == 1 && errs[0] == "Ensure this value is less than or equal to 2147483647." {
			// The write-only serializer field has no maximum; an oversized
			// version is valid input but cannot match the persisted integer.
			values["expected_version"] = string(raw)
			errs = nil
			value = -1
		}
		if len(errs) == 1 && errs[0] == "Ensure this value is greater than or equal to 0." {
			errs[0] = "Ensure this value is greater than or equal to 1."
		}
		if len(errs) == 0 && value == 0 {
			errs = []string{"Ensure this value is greater than or equal to 1."}
		}
		if len(errs) > 0 {
			problems["expected_version"] = errs
		} else if value != -1 {
			values["expected_version"] = value
		}
	}
	if raw, present := input["defaults"]; present {
		var attrs map[string]any
		if jsonType(raw) == "NoneType" {
			problems["defaults"] = []string{"This field may not be null."}
		} else if json.Unmarshal(raw, &attrs) != nil || attrs == nil || len(attrs) > 50 {
			problems["defaults"] = []string{"Bis zu 50 benannte Zusatzfelder sind erlaubt."}
		} else {
			for key, value := range attrs {
				if key == "" || key != strings.TrimSpace(key) || utf8.RuneCountInString(key) > 100 {
					problems["defaults"] = []string{"Feldnamen benötigen 1–100 Zeichen ohne äußere Leerzeichen."}
					break
				}
				text, ok := value.(string)
				if !ok || utf8.RuneCountInString(text) > 2000 {
					problems["defaults"] = []string{"Zusatzwerte müssen Text mit höchstens 2000 Zeichen sein."}
					break
				}
			}
			values["defaults"] = attrs
		}
	}
	return values, problems
}

func inventoryProfileURL(value string) bool {
	u, err := url.Parse(value)
	if err != nil || strings.IndexFunc(value, unicode.IsSpace) >= 0 {
		return false
	}
	switch u.Scheme {
	case "http", "https", "ftp", "ftps":
	default:
		return false
	}
	host := u.Hostname()
	if len(host) > 253 || strings.HasSuffix(u.Host, ":") || len(u.Port()) > 5 {
		return false
	}
	if strings.Contains(host, ":") && !strings.HasPrefix(u.Host, "[") {
		return false
	}
	if strings.EqualFold(host, "localhost") || net.ParseIP(host) != nil {
		return true
	}
	host = strings.TrimSuffix(host, ".")
	parts := strings.Split(host, ".")
	if len(parts) < 2 || utf8.RuneCountInString(parts[len(parts)-1]) < 2 {
		return false
	}
	for _, part := range parts {
		if part == "" || strings.HasPrefix(part, "-") || strings.HasSuffix(part, "-") || utf8.RuneCountInString(part) > 63 {
			return false
		}
		for _, r := range part {
			if !(r >= 0xa1 && r <= 0xffff || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	tld := parts[len(parts)-1]
	if !strings.HasPrefix(strings.ToLower(tld), "xn--") && strings.ContainsAny(tld, "0123456789") {
		return false
	}
	return true
}

func (s *Server) inventoryWriteProfile(c fiber.Ctx) error {
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	id := int64(0)
	if c.Method() != fiber.MethodPost {
		id, err = identifier(c)
		if err != nil {
			return err
		}
		if id == 0 {
			return fiber.NewError(404, "No DeviceProfile matches the given query.")
		}
	}
	var output inventoryProfile
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var before map[string]any
		if id != 0 {
			var visible int64
			if err := inventoryVisibleProfiles(tx, c).Where("id=?", id).Count(&visible).Error; err != nil {
				return err
			}
			if visible == 0 {
				return fiber.NewError(404, "No DeviceProfile matches the given query.")
			}
			before, err = readRow(tx, "qdt_inventory_deviceprofile", id, true)
			if err != nil {
				return err
			}
		}
		values, problems := inventoryProfileValues(input, c.Method() != fiber.MethodPatch)
		if clientID, present := values["client_id"]; present {
			var exists int64
			clients := clientSiteScope(tx.Table("clients_site x"), c, false, false).Select("x.client_id")
			if err := tx.Table("clients_client").Where("id=? AND id IN (?)", clientID, clients).Count(&exists).Error; err != nil {
				return err
			}
			if exists == 0 {
				problems["client"] = []string{fmt.Sprintf(`Invalid pk "%v" - object does not exist.`, clientID)}
			}
		}
		if len(problems) > 0 {
			return problems
		}
		merged := map[string]any{"name": "", "category": "other", "manufacturer": "", "model_name": "", "documentation_url": "", "notes": "", "defaults": map[string]any{}}
		for key, value := range before {
			merged[key] = value
		}
		for key, value := range values {
			merged[key] = value
		}
		var duplicate int64
		if err := tx.Table("qdt_inventory_deviceprofile").Where("client_id=? AND name=? AND id<>?", merged["client_id"], merged["name"], id).Count(&duplicate).Error; err != nil {
			return err
		}
		if duplicate > 0 {
			return validationError{"non_field_errors": {"The fields client, name must make a unique set."}}
		}
		sites := clientSiteScope(tx.Table("clients_site x"), c, false, false).Select("x.id")
		var hiddenSites int64
		if err := tx.Table("clients_site").Where("client_id=? AND id NOT IN (?)", merged["client_id"], sites).Count(&hiddenSites).Error; err != nil {
			return err
		}
		if hiddenSites > 0 {
			return validationError{"client": {"Profiländerungen erfordern Zugriff auf alle Standorte des Kunden."}}
		}
		if before != nil {
			if fmt.Sprint(merged["client_id"]) != fmt.Sprint(before["client_id"]) {
				return validationError{"client": {"Der Kunde eines bestehenden Profils kann nicht geändert werden."}}
			}
			if merged["category"] != before["category"] {
				var assigned int64
				if err := tx.Table("qdt_inventory_asset").Where("profile_id=?", id).Count(&assigned).Error; err != nil {
					return err
				}
				if assigned > 0 {
					return validationError{"category": {"Die Kategorie eines zugewiesenen Profils kann nicht geändert werden."}}
				}
			}
			if fmt.Sprint(values["expected_version"]) != fmt.Sprint(before["version"]) {
				return fiber.NewError(409, "Der Datensatz wurde zwischenzeitlich geändert. Bitte neu laden.")
			}
		}
		delete(values, "expected_version")
		if before == nil {
			values = merged
			delete(values, "expected_version")
		}
		if defaults, present := values["defaults"]; present {
			raw, err := json.Marshal(defaults)
			if err != nil {
				return err
			}
			values["defaults"] = gorm.Expr("?::jsonb", string(raw))
		}
		values["updated_at"] = time.Now().UTC()
		if id == 0 {
			values["version"] = 1
			if err := tx.Table("qdt_inventory_deviceprofile").Clauses(clause.Returning{Columns: []clause.Column{{Name: "id"}}}).Create(values).Error; err != nil {
				return err
			}
			id = int64(checkResultInt(values["id"]))
		} else {
			version, _ := pyInt(before["version"])
			values["version"] = version + 1
			if err := tx.Table("qdt_inventory_deviceprofile").Where("id=?", id).Updates(values).Error; err != nil {
				return err
			}
		}
		return tx.Table("qdt_inventory_deviceprofile").Where("id=?", id).Take(&output).Error
	})
	if err != nil {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23505" {
			return validationError{"non_field_errors": {"Inventarnummer, Quellenzuordnung oder Profilname ist bereits vergeben."}}
		}
		return err
	}
	if c.Method() == fiber.MethodPost {
		c.Status(201)
	}
	return c.JSON(output)
}
