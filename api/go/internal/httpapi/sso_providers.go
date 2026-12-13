package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"strconv"
	"strings"
	"unicode"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SSO (ee/sso) administration: allauth SocialApp CRUD, SSO core settings and
// social-account disconnection. Rows live in the allauth tables so Django and
// Go can serve the same database during the cutover.

const ssoSecretMask = "••••••••"

type ssoApp struct {
	ID         int64 `gorm:"primaryKey"`
	Provider   string
	ProviderID string
	Name       string
	ClientID   string
	Secret     string
	Settings   json.RawMessage
}

func (ssoApp) TableName() string { return "socialaccount_socialapp" }

type ssoHandlers struct {
	*Server
	origins []string // CORS_ALLOWED_ORIGINS, the first is Django's frontend URL
	apiBase string   // public API base URL, e.g. https://rmm.example.com/api
	// allowedDomains gates SSO to staff addresses; empty refuses every login.
	allowedDomains []string
}

func (s *Server) registerSSO(app *fiber.App) {
	h := &ssoHandlers{Server: s, apiBase: strings.TrimRight(strings.TrimSpace(os.Getenv("SSO_API_BASE_URL")), "/"),
		allowedDomains: ssoAllowedDomains(os.Getenv("QDT_SSO_ALLOWED_EMAIL_DOMAINS"))}
	if base := strings.TrimRight(strings.TrimSpace(os.Getenv("AGENT_BASE_URL")), "/"); base != "" {
		ssoCheckTokenURL = base + "/api/v2/checktoken" // Django's CHECK_TOKEN_URL
	}
	for _, origin := range strings.Split(os.Getenv("CORS_ALLOWED_ORIGINS"), ",") {
		if origin = strings.TrimSpace(origin); origin != "" {
			h.origins = append(h.origins, origin)
		}
	}
	// AccountsPerms: GET lists, every other method (HEAD included) manages.
	read := []fiber.Handler{s.authenticate, requireRead("can_list_accounts", "can_manage_accounts")}
	manage := []fiber.Handler{s.authenticate, require("can_manage_accounts")}
	rm := []string{fiber.MethodGet, fiber.MethodHead}
	pk := "/accounts/ssoproviders/:pk<regex(^[0-9]+$)>/"
	app.Add(rm, "/accounts/ssoproviders/", read[0], read[1], h.listProviders)
	app.Post("/accounts/ssoproviders/", manage[0], manage[1], h.addProvider)
	app.Put(pk, manage[0], manage[1], h.updateProvider)
	app.Delete(pk, manage[0], manage[1], h.deleteProvider)
	app.Add(rm, "/accounts/ssoproviders/settings/", read[0], read[1], h.getSSOSettings)
	app.Post("/accounts/ssoproviders/settings/", manage[0], manage[1], h.updateSSOSettings)
	app.Delete("/accounts/ssoproviders/account/", manage[0], manage[1], h.disconnectAccount)
	h.registerFlow(app)
}

func (h *ssoHandlers) callbackURL(providerID string) *string {
	if h.apiBase == "" {
		return nil
	}
	value := h.apiBase + "/accounts/oidc/" + providerID + "/login/callback/"
	return &value
}

func (h *ssoHandlers) listProviders(c fiber.Ctx) error {
	var apps []ssoApp
	if err := h.DB.WithContext(c.Context()).Order("id").Find(&apps).Error; err != nil {
		return err
	}
	var origin *string
	if len(h.origins) > 0 {
		origin = &h.origins[0]
	}
	result := make([]fiber.Map, 0, len(apps))
	for _, app := range apps {
		settings := map[string]json.RawMessage{}
		_ = json.Unmarshal(app.Settings, &settings)
		row := fiber.Map{
			"id": app.ID, "name": app.Name, "provider": app.Provider, "provider_id": app.ProviderID,
			"client_id": app.ClientID, "settings": app.Settings,
			"callback_url": h.callbackURL(app.ProviderID), "javascript_origin_url": origin,
			// Django returns the plaintext secret; Go never does. A masked value
			// sent back on PUT keeps the stored secret.
			"secret": "",
		}
		if app.Secret != "" {
			row["secret"] = ssoSecretMask
		}
		if app.Settings == nil {
			row["settings"] = json.RawMessage("{}")
		}
		// DRF's ReadOnlyField skips absent settings keys.
		for _, key := range []string{"server_url", "role"} {
			if value, ok := settings[key]; ok {
				row[key] = value
			}
		}
		result = append(result, row)
	}
	return c.JSON(result)
}

// ssoProviderID matches re.sub(r"[^A-Za-z0-9\s]", "", name).replace(" ", "-").
func ssoProviderID(name string) string {
	var out strings.Builder
	for _, r := range name {
		switch {
		case r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			out.WriteRune(r)
		case r == ' ':
			out.WriteByte('-')
		case unicode.IsSpace(r) || (r >= 0x1c && r <= 0x1f):
			out.WriteRune(r) // Python's \s, which str.replace leaves untouched
		}
	}
	return out.String()
}

// jsonFalsy reports Python falsiness for decoded JSON values (`x or None`).
func jsonFalsy(raw json.RawMessage) bool {
	switch strings.TrimSpace(string(raw)) {
	case "null", "false", "0", `""`, "[]", "{}", "0.0", "-0", "-0.0":
		return true
	}
	var number float64
	return json.Unmarshal(raw, &number) == nil && number == 0
}

// ssoSettingsInput builds {"server_url": ..., "role": ... or None}; Django
// raises KeyError (500) for missing keys, Go answers 400.
func ssoSettingsInput(input map[string]json.RawMessage) (string, error) {
	problems := validationError{}
	for _, key := range []string{"server_url", "role"} {
		if _, ok := input[key]; !ok {
			problems[key] = []string{"This field is required."}
		}
	}
	if len(problems) > 0 {
		return "", problems
	}
	role := input["role"]
	if jsonFalsy(role) {
		role = json.RawMessage("null")
	}
	settings, err := json.Marshal(map[string]json.RawMessage{"server_url": input["server_url"], "role": role})
	return string(settings), err
}

// ssoRoleGuard keeps non-superusers from making SSO sign-ups superusers. The
// role is read as ssoProviderRole reads it; an unparsable role grants nothing.
func ssoRoleGuard(tx *gorm.DB, c fiber.Ctx, raw json.RawMessage) error {
	if principalSuperuser(principal(c)) {
		return nil
	}
	id, err := strconv.ParseInt(strings.Trim(string(raw), `"`), 10, 64)
	if err != nil {
		return nil
	}
	super, err := roleSuperuser(tx, &id)
	if err != nil {
		return err
	}
	if super {
		return fiber.NewError(403, superuserOnly)
	}
	return nil
}

func (h *ssoHandlers) addProvider(c fiber.Ctx) error {
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	settings, err := ssoSettingsInput(input)
	if err != nil {
		return err
	}
	if err := ssoRoleGuard(h.DB.WithContext(c.Context()), c, input["role"]); err != nil {
		return err
	}
	problems := validationError{}
	values := map[string]any{"provider": "openid_connect", "key": "", "secret": "", "settings": gorm.Expr("?::jsonb", settings)}
	for field, limit := range map[string]int{"name": 40, "client_id": 191, "secret": 191} {
		raw, ok := input[field]
		if !ok {
			if field != "secret" {
				problems[field] = []string{"This field is required."}
			}
			continue
		}
		value, messages := charField(raw, limit, false, field == "secret")
		if len(messages) > 0 {
			problems[field] = messages
			continue
		}
		values[field] = *value
	}
	if len(problems) > 0 {
		return problems
	}
	var rawName string
	if json.Unmarshal(input["name"], &rawName) != nil {
		rawName = string(input["name"]) // DRF accepts numbers as strings
	}
	values["provider_id"] = ssoProviderID(rawName)
	if len([]rune(values["provider_id"].(string))) > 200 {
		return validationError{"provider_id": {"Ensure this field has no more than 200 characters."}}
	}
	if err := h.DB.WithContext(c.Context()).Table("socialaccount_socialapp").Create(values).Error; err != nil {
		return err
	}
	return c.JSON("ok")
}

func (h *ssoHandlers) updateProvider(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	return h.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var app ssoApp
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&app, id).Error; err != nil {
			return lookupError(err, "SocialApp")
		}
		input, err := jsonObject(c)
		if err != nil {
			return err
		}
		settings, err := ssoSettingsInput(input)
		if err != nil {
			return err
		}
		if err := ssoRoleGuard(tx, c, input["role"]); err != nil {
			return err
		}
		values := map[string]any{"settings": gorm.Expr("?::jsonb", settings)}
		problems := validationError{}
		for field, limit := range map[string]int{"client_id": 191, "secret": 191} {
			raw, ok := input[field]
			if !ok {
				continue
			}
			value, messages := charField(raw, limit, false, field == "secret")
			if len(messages) > 0 {
				problems[field] = messages
				continue
			}
			if field == "secret" && strings.Contains(*value, "•") {
				continue // the masked listing value: keep the stored secret
			}
			values[field] = *value
		}
		if len(problems) > 0 {
			return problems
		}
		if err := tx.Table("socialaccount_socialapp").Where("id = ?", id).Updates(values).Error; err != nil {
			return err
		}
		return c.JSON("ok")
	})
}

func (h *ssoHandlers) deleteProvider(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	return h.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var app ssoApp
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&app, id).Error; err != nil {
			return lookupError(err, "SocialApp")
		}
		// SocialToken.app cascades; social accounts reference the provider by name.
		if err := tx.Exec("DELETE FROM socialaccount_socialtoken WHERE app_id = ?", id).Error; err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM socialaccount_socialapp WHERE id = ?", id).Error; err != nil {
			return err
		}
		return c.JSON("ok")
	})
}

func (h *ssoHandlers) disconnectAccount(c fiber.Ctx) error {
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	lookup := map[string]string{}
	for field, column := range map[string]string{"account": "uid", "provider": "provider"} {
		raw, ok := input[field]
		if !ok {
			return validationError{field: {"This field is required."}}
		}
		var value string
		switch jsonType(raw) {
		case "str":
			_ = json.Unmarshal(raw, &value)
		case "int", "float", "bool":
			value = string(raw)
		default:
			return validationError{field: {"Not a valid string."}}
		}
		lookup[column] = value
	}
	return h.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var account struct{ ID int64 }
		err := tx.Table("socialaccount_socialaccount").Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").
			Where("uid = ? AND provider = ?", lookup["uid"], lookup["provider"]).Take(&account).Error
		if err != nil {
			return lookupError(err, "SocialAccount")
		}
		if err := tx.Exec("DELETE FROM socialaccount_socialtoken WHERE account_id = ?", account.ID).Error; err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM socialaccount_socialaccount WHERE id = ?", account.ID).Error; err != nil {
			return err
		}
		return c.JSON("ok")
	})
}

func (h *ssoHandlers) getSSOSettings(c fiber.Ctx) error {
	core, err := readCore(h.DB.WithContext(c.Context()), false)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"block_local_user_logon": core["block_local_user_logon"], "sso_enabled": core["sso_enabled"]})
}

// djangoBool mirrors BooleanField.to_python; ok=false is Django's ValidationError.
func djangoBool(raw json.RawMessage) (bool, bool) {
	switch strings.TrimSpace(string(raw)) {
	case "true", "1", `"t"`, `"True"`, `"1"`:
		return true, true
	case "false", "0", `"f"`, `"False"`, `"0"`:
		return false, true
	}
	return false, false
}

const ssoSponsorMessage = "This feature requires a Tier 1 or higher sponsorship: https://docs.tacticalrmm.com/sponsor"

func (h *ssoHandlers) updateSSOSettings(c fiber.Ctx) error {
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	parsed := map[string]bool{}
	for _, field := range []string{"block_local_user_logon", "sso_enabled"} {
		raw, ok := input[field]
		if !ok {
			return validationError{field: {"This field is required."}}
		}
		value, valid := djangoBool(raw)
		if !valid {
			return c.Status(fiber.StatusLocked).JSON(ssoSponsorMessage)
		}
		parsed[field] = value
	}
	// Fail safe so local logons cannot be locked out.
	if !parsed["sso_enabled"] {
		parsed["block_local_user_logon"] = false
	}
	before, err := readCore(h.DB.WithContext(c.Context()), false)
	if err != nil {
		return err
	}
	if parsed["sso_enabled"] && before["sso_enabled"] != true {
		valid, err := h.codeSignTokenValid(c)
		if err != nil {
			return err
		}
		if !valid {
			return c.Status(fiber.StatusLocked).JSON(ssoSponsorMessage)
		}
	}
	err = h.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		before, err := readCore(tx, true)
		if err != nil {
			return err
		}
		// BaseAuditModel serializes before it stamps created_by/modified_by.
		after := map[string]any{}
		for key, value := range before {
			after[key] = value
		}
		after["block_local_user_logon"], after["sso_enabled"] = parsed["block_local_user_logon"], parsed["sso_enabled"]
		if !sameJSON(before, after) {
			if err := coreAudit(tx, c, "GetUpdateSSOSettings", "modify", "coresettings", "Global Site Settings", nil, before, after, coreSecretFields); err != nil {
				return err
			}
		}
		// Django saves with update_fields: audit attribution is not persisted.
		return tx.Table(coreSettingsTable).Where("id = ?", before["id"]).
			Updates(map[string]any{"block_local_user_logon": parsed["block_local_user_logon"], "sso_enabled": parsed["sso_enabled"]}).Error
	})
	if err != nil {
		return err
	}
	if h.Cache != nil {
		_ = h.Cache.Del(c.Context(), ":1:core_settings").Err() // Django's get_core_settings cache
	}
	return c.JSON("ok")
}

// codeSignTokenValid ports core.utils.token_is_valid: the stored sponsorship
// token is valid when the license service answers 200.
func (h *ssoHandlers) codeSignTokenValid(c fiber.Ctx) (bool, error) {
	row, err := readRow(h.DB.WithContext(c.Context()), "core_codesigntoken", 0, false)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	token, _ := row["token"].(string)
	if token == "" {
		return false, nil
	}
	endpoint, err := url.Parse(h.AgentAPIURL)
	if err != nil || endpoint.Hostname() == "" {
		return false, nil
	}
	body, _ := json.Marshal(map[string]string{"token": token, "api": endpoint.Hostname()})
	response, err := ssoPost(c.Context(), ssoCheckTokenURL, bytes.NewReader(body))
	if err != nil {
		return false, nil
	}
	defer response.Body.Close()
	return response.StatusCode == 200, nil
}
