package httpapi

import (
	"encoding/json"
	"strings"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// Values are audited redacted: keystore entries commonly hold credentials.
var keyStoreModel = auditedModel{
	table: "core_globalkvstore", object: "globalkvstore", label: "GlobalKVStore",
	addView: "GetAddKeyStore", changeView: "UpdateDeleteKeyStore",
	columns:  []string{"name", "value"},
	parsers:  map[string]parser{"name": charSpec(25, false, false), "value": charSpec(unlimited, false, false)},
	defaults: map[string]any{"name": "", "value": ""},
	secrets:  []string{"value"},
}

// System keys are written and read only by server code (S3 backup target,
// SNMP probe API keys, Wazuh connector). The generic keystore API neither
// shows nor changes them, and nobody may create one there: an entry named
// qdt_backup_s3_endpoint would redirect the server backup.
var systemKeyPrefixes = []string{"qdt_", "snmp_api_key_", "wazuh_"}

func systemKeyName(name string) bool {
	for _, prefix := range systemKeyPrefixes {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// Keys named as token_key by a Matrix channel hold bot tokens. Admins keep
// managing them in the keystore, but the value is write-only there.
const keyStoreMaskedValue = "********"

func channelTokenKeys(db *gorm.DB) (map[string]bool, error) {
	var names []string
	if err := db.Table("alerts_matrixchannel").Distinct().Pluck("token_key", &names).Error; err != nil {
		return nil, err
	}
	keys := make(map[string]bool, len(names))
	for _, name := range names {
		keys[name] = true
	}
	return keys, nil
}

// scriptGlobalAllowed: {{global.*}} must not reach system secrets. SNMP keys
// (bound to the agent's site in checkSiteBoundGlobal) and the Wazuh install
// inputs are script inputs by design.
func scriptGlobalAllowed(db *gorm.DB, name string) (bool, error) {
	if strings.HasPrefix(name, "qdt_") {
		return false, nil
	}
	var count int64
	err := db.Table("alerts_matrixchannel").Where("token_key = ?", name).Count(&count).Error
	return count == 0, err
}

func (s *Server) keyStoreList(c fiber.Ctx) error {
	db := s.DB.WithContext(c.Context())
	rows, err := listRows(db, keyStoreModel.table)
	if err != nil {
		return err
	}
	tokens, err := channelTokenKeys(db)
	if err != nil {
		return err
	}
	visible := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		name, _ := row["name"].(string)
		if systemKeyName(name) {
			continue
		}
		if tokens[name] {
			row["value"] = keyStoreMaskedValue
		}
		visible = append(visible, row)
	}
	return c.JSON(visible)
}

func (s *Server) keyStoreCreate() fiber.Handler {
	create := keyStoreModel.create(s)
	return func(c fiber.Ctx) error {
		input, err := jsonObject(c)
		if err != nil {
			return err
		}
		if err := rejectSystemKeyName(input); err != nil {
			return err
		}
		return create(c)
	}
}

// keyStoreChange guards update and delete: system keys look absent, and a
// masked token value sent back unchanged keeps the stored token.
func (s *Server) keyStoreChange(next fiber.Handler, update bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := identifier(c)
		if err != nil {
			return err
		}
		db := s.DB.WithContext(c.Context())
		var row struct{ Name, Value string }
		if err := db.Table(keyStoreModel.table).Select("name,value").Where("id = ?", id).Take(&row).Error; err != nil {
			return lookupError(err, keyStoreModel.label)
		}
		if systemKeyName(row.Name) {
			return lookupError(gorm.ErrRecordNotFound, keyStoreModel.label)
		}
		if !update {
			return next(c)
		}
		input, err := jsonObject(c)
		if err != nil {
			return err
		}
		if err := rejectSystemKeyName(input); err != nil {
			return err
		}
		var value string
		if json.Unmarshal(input["value"], &value) == nil && value == keyStoreMaskedValue {
			input["value"], _ = json.Marshal(row.Value)
			body, err := json.Marshal(input)
			if err != nil {
				return err
			}
			c.Request().SetBody(body)
		}
		return next(c)
	}
}

func rejectSystemKeyName(input map[string]json.RawMessage) error {
	var name string
	if raw, ok := input["name"]; ok && json.Unmarshal(raw, &name) == nil && systemKeyName(strings.TrimSpace(name)) {
		return validationError{"name": {"Names starting with " + strings.Join(systemKeyPrefixes, ", ") + " are reserved for system keys."}}
	}
	return nil
}
