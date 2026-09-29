package httpapi

import (
	"encoding/json"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
)

func reportISO(t time.Time) string {
	stamp := t.Format("2006-01-02T15:04:05")
	if t.Nanosecond() != 0 {
		stamp += t.Format(".000000")
	}
	return stamp + t.Format("-07:00")
}

func reportInventoryValue(value any) string {
	if list, ok := value.([]any); ok {
		parts := make([]string, len(list))
		for i, item := range list {
			parts[i] = reportInventoryValue(item)
		}
		if len(parts) == 0 {
			return "Unbekannt"
		}
		return strings.Join(parts, "; ")
	}
	if value == nil {
		return "Unbekannt"
	}
	if text, ok := value.(string); ok && text == "" {
		return "Unbekannt"
	}
	if _, ok := value.(map[string]any); ok {
		return "Unbekannt"
	}
	text := reportTopicText(value)
	for _, prefix := range []string{"unknown ", "error getting ", "graphics info requires"} {
		if strings.HasPrefix(strings.ToLower(text), prefix) {
			return "Unbekannt"
		}
	}
	return text
}

// PostgreSQL jsonb returns object keys in length/byte order. Preserve that order
// when reproducing Python's defaults-then-overrides inventory attributes.
func reportJSONKeys(object map[string]any) []string {
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if len(keys[i]) != len(keys[j]) {
			return len(keys[i]) < len(keys[j])
		}
		return keys[i] < keys[j]
	})
	return keys
}

func reportAssetDetails(db *gorm.DB, source string, sites map[int64]int64, clientID int64) (map[int64][][2]any, error) {
	result := map[int64][][2]any{}
	if len(sites) == 0 {
		return result, nil
	}
	ids := make([]int64, 0, len(sites))
	for id := range sites {
		ids = append(ids, id)
	}
	var rows []struct{ Asset, Profile json.RawMessage }
	if err := db.Table("qdt_inventory_asset a").Joins("LEFT JOIN qdt_inventory_deviceprofile p ON p.id=a.profile_id").
		Where("a."+source+" IN ?", ids).Select("to_jsonb(a) AS asset,to_jsonb(p) AS profile").Order("a.inventory_number,a.id").Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		asset, err := decodeRow(row.Asset)
		if err != nil {
			return nil, err
		}
		profile := map[string]any{}
		if len(row.Profile) > 0 && string(row.Profile) != "null" {
			profile, err = decodeRow(row.Profile)
			if err != nil {
				return nil, err
			}
		}
		id := int64(checkResultInt(asset[source]))
		if int64(checkResultInt(asset["site_id"])) != sites[id] || (len(profile) > 0 && int64(checkResultInt(profile["client_id"])) != clientID) {
			continue
		}
		values := [][2]any{}
		for _, field := range [][2]string{{"Inventarnummer", "inventory_number"}, {"Gepflegter Name", "name"}, {"Profil", "profile"}, {"Lebenszyklus", "state"}, {"Raum / Rack", "location"}, {"Verantwortlich", "assigned_to"}, {"Lieferant", "supplier"}, {"Kaufdatum", "purchase_date"}, {"Garantieende", "warranty_until"}, {"Wartung fällig", "maintenance_due"}, {"Dokumentation", "documentation_url"}, {"Notizen", "notes"}} {
			value := asset[field[1]]
			if field[1] == "profile" {
				value = profile["name"]
			}
			values = append(values, [2]any{field[0], value})
		}
		defaults, _ := profile["defaults"].(map[string]any)
		attributes, _ := asset["attributes"].(map[string]any)
		keys := reportJSONKeys(defaults)
		for _, key := range reportJSONKeys(attributes) {
			if _, ok := defaults[key]; !ok {
				keys = append(keys, key)
			}
		}
		for _, key := range keys {
			value, ok := attributes[key]
			if !ok {
				value = defaults[key]
			}
			values = append(values, [2]any{key, value})
		}
		result[id] = values
	}
	return result, nil
}
