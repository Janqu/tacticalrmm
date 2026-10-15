package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/amidaware/tacticalrmm/api/go/internal/database"
	"github.com/gofiber/fiber/v3"
	"golang.org/x/net/idna"
	"gorm.io/gorm"
)

// Native POST/PUT/DELETE for checks (checks/views.py GetAddChecks and
// GetUpdateDeleteCheck). Checks have no remote side effect; Django only clears
// the agent/policy check caches and writes BaseAuditModel entries.

func (s *Server) registerCheckWrites(app *fiber.App) {
	manage := require("can_manage_checks")
	pk := ":pk<regex(^[0-9]+$)>"
	app.Post("/checks/", s.authenticate, manage, s.addCheck)
	// Django routes the policy alias to GetAddChecks.post(self, request), which
	// does not accept the URL's policy kwarg: an authorized POST is a TypeError.
	app.Post("/automation/policies/:policy<regex(^[0-9]+$)>/checks/", s.authenticate, manage, djangoAliasPostError)
	app.Put("/checks/"+pk+"/", s.authenticate, manage, s.editCheck)
	app.Delete("/checks/"+pk+"/", s.authenticate, manage, s.deleteCheck)
}

func djangoAliasPostError(fiber.Ctx) error {
	return errors.New("django view rejects the policy URL keyword argument")
}

// pythonError marks paths where the Django view raises KeyError/TypeError (500).
var pythonError = errors.New("django view raised an unhandled exception")

// ---- DRF field emulation shared by check and task writes ----

func nullable(spec parser) parser {
	return func(raw json.RawMessage) (any, any) {
		if jsonType(raw) == "NoneType" {
			return nil, nil
		}
		return spec(raw)
	}
}

// drfChoice is a ModelSerializer ChoiceField; blank choice fields accept "".
func drfChoice(null, blank bool, choices ...string) parser {
	return func(raw json.RawMessage) (any, any) {
		if null && jsonType(raw) == "NoneType" {
			return nil, nil
		}
		if blank && string(bytes.TrimSpace(raw)) == `""` {
			return "", nil
		}
		return choiceSpec(choices...)(raw)
	}
}

var pyDecimalSuffix = regexp.MustCompile(`\.0*\s*$`)

// drfInt is IntegerField: int(re.sub(r'\.0*\s*$', ”, str(data))) and bounds.
func drfInt(null bool, min, max int64) parser {
	return func(raw json.RawMessage) (any, any) {
		invalid := []string{"A valid integer is required."}
		text := string(bytes.TrimSpace(raw))
		switch jsonType(raw) {
		case "NoneType":
			if null {
				return nil, nil
			}
			return nil, []string{"This field may not be null."}
		case "str":
			if json.Unmarshal(raw, &text) != nil {
				return nil, invalid
			}
			if utf8.RuneCountInString(text) > 1000 {
				return nil, []string{"String value too large."}
			}
		case "float":
			f, err := strconv.ParseFloat(text, 64)
			// Python prints floats >= 1e16 in exponent form, which int() rejects.
			if err != nil || f != math.Trunc(f) || math.Abs(f) >= 1e16 {
				return nil, invalid
			}
			text = strconv.FormatInt(int64(f), 10)
		case "int":
		default:
			return nil, invalid
		}
		n, ok := pyIntText(pyDecimalSuffix.ReplaceAllString(text, ""))
		if !ok {
			return nil, invalid
		}
		if n.Cmp(big.NewInt(min)) < 0 {
			return nil, []string{fmt.Sprintf("Ensure this value is greater than or equal to %d.", min)}
		}
		if n.Cmp(big.NewInt(max)) > 0 {
			return nil, []string{fmt.Sprintf("Ensure this value is less than or equal to %d.", max)}
		}
		return n.Int64(), nil
	}
}

// pyIntText is Python's int(str): surrounding whitespace, sign, digit underscores.
func pyIntText(text string) (*big.Int, bool) {
	text = strings.TrimFunc(text, unicode.IsSpace)
	sign := ""
	if text != "" && (text[0] == '+' || text[0] == '-') {
		sign, text = text[:1], text[1:]
	}
	if text == "" || text[0] == '_' || text[len(text)-1] == '_' || strings.Contains(text, "__") {
		return nil, false
	}
	text = strings.ReplaceAll(text, "_", "")
	if strings.Trim(text, "0123456789") != "" {
		return nil, false
	}
	return new(big.Int).SetString(sign+text, 10)
}

// drfList is a ListField for an ArrayField; blank=False arrays reject [].
func drfList(child parser, null, allowEmpty bool) parser {
	return func(raw json.RawMessage) (any, any) {
		kind := jsonType(raw)
		if kind == "NoneType" {
			if null {
				return nil, nil
			}
			return nil, []string{"This field may not be null."}
		}
		var items []json.RawMessage
		if kind != "list" || json.Unmarshal(raw, &items) != nil {
			return nil, []string{fmt.Sprintf("Expected a list of items but got type \"%s\".", kind)}
		}
		if len(items) == 0 && !allowEmpty {
			return nil, []string{"This list may not be empty."}
		}
		values, problems := make([]any, len(items)), map[string]any{}
		for i, item := range items {
			value, problem := child(item)
			if problem != nil {
				problems[strconv.Itoa(i)] = problem
			} else {
				values[i] = value
			}
		}
		if len(problems) > 0 {
			return nil, problems
		}
		return values, nil
	}
}

func nonNullBool(raw json.RawMessage) (any, any) { return boolSpec(raw) }

// relatedFields validates PrimaryKeyRelatedFields; parseFields handles the rest.
func relatedFields(tx *gorm.DB, input map[string]json.RawMessage, tables map[string]string, values map[string]any, problems nestedValidation) error {
	for field, table := range tables {
		raw, ok := input[field]
		if !ok {
			continue
		}
		if jsonType(raw) == "bool" {
			problems[field] = []string{"Incorrect type. Expected pk value, received bool."}
			continue
		}
		id, msgs, err := nullableRelation(tx, raw, table)
		if err != nil {
			return err
		}
		if len(msgs) > 0 {
			problems[field] = msgs
		} else if id == nil {
			values[field] = nil
		} else {
			values[field] = *id
		}
	}
	return nil
}

// validateSerializer runs field parsers plus related lookups, collecting errors.
func validateSerializer(tx *gorm.DB, input map[string]json.RawMessage, parsers map[string]parser, related map[string]string) (map[string]any, nestedValidation, error) {
	// Unlike parseFields, keep valid values: field validators such as
	// validate_actions still run when sibling fields fail.
	values, problems := map[string]any{}, nestedValidation{}
	for field, parse := range parsers {
		if raw, ok := input[field]; ok {
			if value, problem := parse(raw); problem != nil {
				problems[field] = problem
			} else {
				values[field] = value
			}
		}
	}
	if err := relatedFields(tx, input, related, values, problems); err != nil {
		return nil, nil, err
	}
	return values, problems, nil
}

// rawTruthy is Python truthiness of a raw JSON request value.
func rawTruthy(raw json.RawMessage) bool {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var v any
	return decoder.Decode(&v) == nil && pyTruthy(v)
}

// valueTruthy is Python truthiness of a validated serializer value.
func valueTruthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case int64:
		return x != 0
	case string:
		return x != ""
	case []any:
		return len(x) > 0
	}
	return true
}

// pythonAgentLookup is str(value) for Agent.objects.get(agent_id=value).
func pythonAgentLookup(raw json.RawMessage) (string, bool) {
	switch jsonType(raw) {
	case "str":
		var text string
		return text, json.Unmarshal(raw, &text) == nil
	case "int":
		return string(bytes.TrimSpace(raw)), true
	}
	return "", false // no stored agent_id renders like these Python values
}

// lookupRequestAgent resolves the view's data["agent"] agent_id and scope.
func (s *Server) lookupRequestAgent(tx *gorm.DB, c fiber.Ctx, raw json.RawMessage) (int64, string, error) {
	agentID, ok := pythonAgentLookup(raw)
	var agent struct {
		ID      int64
		AgentID string
		Plat    string
		Version string
	}
	if !ok {
		return 0, "", agentNotFound()
	}
	if err := tx.Table("agents_agent").Select("id,agent_id,plat,version").Where("agent_id = ?", agentID).Take(&agent).Error; err != nil {
		return 0, "", lookupError(err, "Agent")
	}
	if err := s.hasPermOnAgent(c, agent.AgentID); err != nil {
		return 0, "", err
	}
	return agent.ID, agent.Version, nil
}

// requestObject is request.data.copy() followed by dict access in the views:
// a JSON null or array raises AttributeError (500) rather than a DRF 400.
func requestObject(c fiber.Ctx) (map[string]json.RawMessage, error) {
	input, err := jsonObject(c)
	var validation validationError
	if errors.As(err, &validation) {
		return nil, pythonError
	}
	return input, err
}

func (s *Server) clearCachePatterns(ctx context.Context, patterns ...string) error {
	if len(patterns) == 0 {
		return nil
	}
	if s.Cache == nil {
		return errors.New("django cache is not configured")
	}
	for _, pattern := range patterns {
		keys, err := s.Cache.Keys(ctx, pattern).Result()
		if err != nil {
			return err
		}
		if len(keys) > 0 {
			if err := s.Cache.Del(ctx, keys...).Err(); err != nil {
				return err
			}
		}
	}
	return nil
}

// ---- Check serializer ----

var checkColumns = []string{"agent", "policy", "overridden_by_policy", "name", "check_type", "email_alert", "text_alert", "dashboard_alert",
	"fails_b4_alert", "run_interval", "alert_severity", "error_threshold", "warning_threshold", "disk", "ip", "script", "script_args", "env_vars",
	"info_return_codes", "warning_return_codes", "success_return_codes", "timeout", "svc_name", "svc_display_name", "pass_if_start_pending",
	"pass_if_svc_not_exist", "restart_if_stopped", "svc_policy_mode", "log_name", "event_id", "event_id_is_wildcard", "event_type", "event_source",
	"event_message", "fail_when", "search_last_days", "number_of_events_b4_alert", "managed_by_policy", "created_by", "modified_by", "hardware_config"}

func checkDefaults() map[string]any {
	return map[string]any{"id": nil, "agent": nil, "policy": nil, "overridden_by_policy": false, "name": nil, "check_type": "diskspace",
		"email_alert": false, "text_alert": false, "dashboard_alert": false, "fails_b4_alert": 1, "run_interval": 0, "alert_severity": "warning",
		"error_threshold": 0, "warning_threshold": 0, "disk": nil, "ip": nil, "script": nil, "script_args": []any{}, "env_vars": []any{},
		"info_return_codes": []any{}, "warning_return_codes": []any{}, "success_return_codes": []any{}, "timeout": nil, "svc_name": nil,
		"svc_display_name": nil, "pass_if_start_pending": nil, "pass_if_svc_not_exist": false, "restart_if_stopped": nil, "svc_policy_mode": nil,
		"log_name": nil, "event_id": nil, "event_id_is_wildcard": false, "event_type": nil, "event_source": nil, "event_message": nil,
		"fail_when": nil, "search_last_days": nil, "number_of_events_b4_alert": 1, "managed_by_policy": false,
		"hardware_config": map[string]any{}, "created_by": nil, "created_time": nil, "modified_by": nil, "modified_time": nil}
}

func checkParsers() map[string]parser {
	char := func(max int) parser { return charSpec(max, true, true) }
	posInt, nullPosInt := drfInt(false, 0, 2147483647), drfInt(true, 0, 2147483647)
	bigint := drfInt(false, math.MinInt64, math.MaxInt64)
	return map[string]parser{
		"overridden_by_policy": nonNullBool, "name": char(255),
		"check_type":      drfChoice(false, false, "diskspace", "ping", "cpuload", "memory", "winsvc", "script", "eventlog", "hardware"),
		"hardware_config": parseHardwareConfig,
		"email_alert":     nonNullBool, "text_alert": nonNullBool, "dashboard_alert": nonNullBool,
		"fails_b4_alert": posInt, "run_interval": posInt,
		"alert_severity":  drfChoice(true, true, "info", "warning", "error"),
		"error_threshold": drfInt(true, 0, 99), "warning_threshold": drfInt(true, 0, 99),
		"disk": char(2), "ip": char(255),
		"script_args":          drfList(charSpec(255, true, true), true, true),
		"env_vars":             drfList(charSpec(unlimited, true, true), true, true),
		"info_return_codes":    drfList(bigint, true, true),
		"warning_return_codes": drfList(bigint, true, true),
		"success_return_codes": drfList(drfInt(false, 0, math.MaxInt64), true, true),
		"timeout":              nullPosInt, "svc_name": char(255), "svc_display_name": char(255),
		"pass_if_start_pending": nullable(boolSpec), "pass_if_svc_not_exist": nonNullBool, "restart_if_stopped": nullable(boolSpec),
		"svc_policy_mode": char(20), "log_name": drfChoice(true, true, "Application", "System", "Security"),
		"event_id": drfInt(true, -2147483648, 2147483647), "event_id_is_wildcard": nonNullBool,
		"event_type":   drfChoice(true, true, "INFO", "WARNING", "ERROR", "AUDIT_SUCCESS", "AUDIT_FAILURE"),
		"event_source": char(255), "event_message": char(unlimited),
		"fail_when":        drfChoice(true, true, "contains", "not_contains"),
		"search_last_days": nullPosInt, "number_of_events_b4_alert": nullPosInt,
		"managed_by_policy": nonNullBool, "created_by": char(255), "modified_by": char(255),
	}
}

var checkRelations = map[string]string{"agent": "agents_agent", "policy": "automation_policy", "script": "scripts_script"}

func checkProjection(row map[string]any) map[string]any {
	out := make(map[string]any, len(row))
	for k, v := range row {
		out[k] = v
	}
	renameAlertFields(out, "agent", "policy", "script")
	return out
}

func readCheckForWrite(tx *gorm.DB, id int64) (map[string]any, error) {
	row, err := readRow(tx, "checks_check", id, true)
	if err != nil {
		return nil, lookupError(err, "Check")
	}
	return checkProjection(row), nil
}

// checkLabels returns readable_desc and Check.__str__ for a serialized check.
func checkLabels(tx *gorm.DB, check map[string]any) (desc, label string, err error) {
	var script *string
	if check["script"] != nil {
		var names []string
		if err := tx.Table("scripts_script").Where("id = ?", check["script"]).Pluck("name", &names).Error; err != nil {
			return "", "", err
		}
		if len(names) > 0 {
			script = &names[0]
		}
	}
	desc, err = checkDescription(check, script)
	if err != nil {
		return "", "", pythonError
	}
	if check["agent"] != nil {
		return desc, desc, nil
	}
	if check["policy"] == nil {
		return "", "", pythonError // self.policy.name on None
	}
	var policy []string
	if err := tx.Table("automation_policy").Where("id = ?", check["policy"]).Pluck("name", &policy).Error; err != nil {
		return "", "", err
	}
	if len(policy) == 0 {
		return "", "", pythonError
	}
	return desc, policy[0] + " - " + desc, nil
}

// checkCachePatterns is Check.save/delete cache invalidation.
func checkCachePatterns(tx *gorm.DB, check map[string]any) ([]string, error) {
	if check["policy"] != nil {
		return []string{":1:site_*_checks", ":1:agent_*_checks"}, nil
	}
	if check["agent"] == nil {
		return nil, nil
	}
	var ids []string
	if err := tx.Table("agents_agent").Where("id = ?", check["agent"]).Pluck("agent_id", &ids).Error; err != nil || len(ids) == 0 {
		return nil, err
	}
	// The exact key, never a pattern: agent IDs may contain glob characters.
	return []string{":1:agent_" + escapeGlob(ids[0]) + "_checks"}, nil
}

func (s *Server) clearCheckCache(c fiber.Ctx, tx *gorm.DB, check map[string]any) error {
	patterns, err := checkCachePatterns(tx, check)
	if err != nil {
		return err
	}
	return s.clearCachePatterns(c.Context(), patterns...)
}

func escapeGlob(text string) string {
	var b strings.Builder
	for _, r := range text {
		if strings.ContainsRune(`*?[]\`, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// ---- CheckSerializer.validate (create only; PUT always drops check_type) ----

func validateNewCheck(tx *gorm.DB, val map[string]any) error {
	kind, ok := val["check_type"]
	if !ok {
		return nil
	}
	column, owner := "agent_id", val["agent"]
	if _, ok := val["agent"]; !ok {
		if owner, ok = val["policy"]; !ok {
			return nil
		}
		column = "policy_id"
	}
	same := func(kind string) *gorm.DB {
		q := tx.Table("checks_check").Where("check_type = ?", kind)
		if owner == nil {
			return q.Where(column + " IS NULL")
		}
		return q.Where(column+" = ?", owner)
	}
	invalid := func(msg string) error { return validationError{"non_field_errors": {msg}} }
	get := func(key string) (any, error) {
		v, ok := val[key]
		if !ok {
			return nil, pythonError // KeyError
		}
		return v, nil
	}
	thresholds := func(greater bool, message string) error {
		w, err := get("warning_threshold")
		if err != nil {
			return err
		}
		if !valueTruthy(w) {
			e, err := get("error_threshold")
			if err != nil {
				return err
			}
			if !valueTruthy(e) {
				return invalid("Warning threshold or Error Threshold must be set")
			}
		}
		e, err := get("error_threshold")
		if err != nil {
			return err
		}
		wi, wok := w.(int64)
		ei, eok := e.(int64)
		if !wok || !eok {
			return pythonError // None compared with int
		}
		if ((greater && wi < ei) || (!greater && wi > ei)) && wi > 0 && ei > 0 {
			return invalid(message)
		}
		return nil
	}
	switch kind {
	case "hardware":
		cfg, err := hardwareConfigFrom(val["hardware_config"])
		if err != nil {
			return err
		}
		var count int64
		if err := same("hardware").Where("hardware_config->>'kind'=?", cfg.Kind).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return invalid("Diese Hardware-Prüfung ist bereits vorhanden.")
		}
	case "diskspace":
		var disks []*string
		if err := same("diskspace").Order("id").Pluck("disk", &disks).Error; err != nil {
			return err
		}
		for _, disk := range disks {
			wanted, err := get("disk")
			if err != nil {
				return err
			}
			text, ok := wanted.(string)
			if !ok || disk == nil {
				return pythonError // `None in str` / `str in None`
			}
			if strings.Contains(*disk, text) {
				return invalid(fmt.Sprintf("A disk check for Drive %s already exists!", text))
			}
		}
		return thresholds(true, "Warning threshold must be greater than Error Threshold")
	case "ping":
		ip, err := get("ip")
		if err != nil {
			return err
		}
		text, _ := ip.(string)
		if !validIPv4(text) && !validIPv6(text) && !validDomain(text) {
			return invalid("Please enter a valid IP address or domain name")
		}
	case "cpuload", "memory":
		var n int64
		if err := same(kind.(string)).Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			return invalid(fmt.Sprintf("A %s check for this agent already exists", kind))
		}
		return thresholds(false, "Warning threshold must be less than Error Threshold")
	}
	return nil
}

// validIPv4/validIPv6/validDomain follow validators 0.24 (cidr=True, host bits allowed).
func validIPv4(value string) bool {
	addr, prefix, ok := splitPrefix(value)
	if !ok {
		return false
	}
	ip, err := netip.ParseAddr(addr)
	if err != nil || !ip.Is4() {
		return false
	}
	if prefix == nil {
		return true
	}
	if pyDigits(*prefix) {
		n, err := strconv.Atoi(*prefix)
		return err == nil && n <= 32
	}
	mask, err := netip.ParseAddr(*prefix)
	if err != nil || !mask.Is4() {
		return false
	}
	bits := uint32(0)
	for _, b := range mask.As4() {
		bits = bits<<8 | uint32(b)
	}
	// Python accepts a netmask (leading ones) or a hostmask (leading zeros).
	return isLeadingOnes(bits) || isLeadingOnes(^bits)
}

func isLeadingOnes(v uint32) bool { return v == 0 || (^v)&((^v)+1) == 0 }

func validIPv6(value string) bool {
	addr, prefix, ok := splitPrefix(value)
	if !ok {
		return false
	}
	ip, err := netip.ParseAddr(addr)
	if err != nil || !ip.Is6() {
		return false
	}
	if prefix == nil {
		return true
	}
	n, err := strconv.Atoi(*prefix)
	return pyDigits(*prefix) && err == nil && n <= 128
}

func splitPrefix(value string) (string, *string, bool) {
	if value == "" {
		return "", nil, false
	}
	parts := strings.Split(value, "/")
	switch len(parts) {
	case 1:
		return parts[0], nil, true
	case 2:
		return parts[0], &parts[1], true
	}
	return "", nil, false
}

func pyDigits(text string) bool { return text != "" && strings.Trim(text, "0123456789") == "" }

var domainPattern = regexp.MustCompile(`(?i)^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9][a-z0-9_\-]{0,61}[a-z]$`)

func validDomain(value string) bool {
	if value == "" || strings.IndexFunc(value, unicode.IsSpace) >= 0 {
		return false
	}
	ascii := value
	if !isASCII(value) {
		// ponytail: UTS-46 lookup approximates Python's IDNA 2003 codec for
		// non-ASCII names; port nameprep exactly if such ping targets matter.
		var err error
		if ascii, err = idna.Lookup.ToASCII(value); err != nil {
			return false
		}
	}
	labels := strings.Split(ascii, ".")
	for _, label := range labels[:len(labels)-1] {
		if len(label) == 0 || len(label) > 63 {
			return false // UnicodeError: label empty or too long
		}
	}
	return len(labels[len(labels)-1]) < 64 && domainPattern.MatchString(ascii)
}

func isASCII(text string) bool {
	for i := 0; i < len(text); i++ {
		if text[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// ---- persistence ----

func checkPayload(check map[string]any) (string, error) {
	row := map[string]any{}
	for k, v := range check {
		row[k] = v
	}
	for _, field := range []string{"agent", "policy", "script"} {
		row[field+"_id"] = row[field]
		delete(row, field)
	}
	payload, err := json.Marshal(row)
	return string(payload), err
}

func checkDBColumns(extra ...string) []string {
	out := []string{}
	for _, column := range checkColumns {
		if column == "agent" || column == "policy" || column == "script" {
			column += "_id"
		}
		out = append(out, column)
	}
	return append(out, extra...)
}

func stampAudit(row map[string]any, actor string, now time.Time, create bool) {
	if text, _ := row["created_by"].(string); text == "" {
		row["created_by"] = actor
	}
	row["modified_by"], row["modified_time"] = actor, now
	if create {
		row["created_time"] = now
	}
}

func (s *Server) addCheck(c fiber.Ctx) error {
	var desc string
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		input, err := requestObject(c)
		if err != nil {
			return err
		}
		if raw, ok := input["agent"]; ok {
			pk, _, err := s.lookupRequestAgent(tx, c, raw)
			if err != nil {
				return err
			}
			input["agent"] = json.RawMessage(strconv.FormatInt(pk, 10))
		}
		kind, ok := input["check_type"]
		if !ok {
			return pythonError
		}
		if string(bytes.TrimSpace(kind)) == `"eventlog"` {
			wildcard, ok := input["event_id_is_wildcard"]
			if !ok {
				return pythonError
			}
			if rawTruthy(wildcard) {
				input["event_id"] = json.RawMessage("0")
			}
		}
		values, problems, err := validateSerializer(tx, input, checkParsers(), checkRelations)
		if err != nil {
			return err
		}
		if len(problems) > 0 {
			return problems
		}
		if err := validateNewCheck(tx, values); err != nil {
			return err
		}
		check := checkDefaults()
		for k, v := range values {
			check[k] = v
		}
		if err := validateHardwareCheck(check); err != nil {
			return err
		}
		// Check.save clears caches before BaseAuditModel.save can fail.
		if err := s.clearCheckCache(c, tx, check); err != nil {
			return err
		}
		var label string
		if desc, label, err = checkLabels(tx, check); err != nil {
			return err
		}
		if err := coreAudit(tx, c, "GetAddChecks", "add", "check", label, nil, nil, check, nil); err != nil {
			return err
		}
		stampAudit(check, principal(c).User.Username, time.Now().UTC(), true)
		payload, err := checkPayload(check)
		if err != nil {
			return err
		}
		names := strings.Join(checkDBColumns("created_time", "modified_time"), ",")
		if err := tx.Exec("INSERT INTO checks_check ("+names+") SELECT "+names+" FROM jsonb_populate_record(NULL::checks_check, ?::jsonb)", payload).Error; err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return coreError(c, err)
	}
	return c.JSON(desc + " was added!")
}

func (s *Server) editCheck(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	var desc string
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		before, err := readCheckForWrite(tx, id)
		if err != nil {
			return err
		}
		// request.data.copy() precedes the scope check; only dict and list copy.
		input, err := jsonObject(c)
		var validation validationError
		isList := false
		if errors.As(err, &validation) {
			if !strings.HasSuffix(validation["non_field_errors"][0], "got list.") {
				return pythonError
			}
			isList = true
		} else if err != nil {
			return err
		}
		if err := s.hasPermOnAgentPK(tx, c, before["agent"]); err != nil {
			return err
		}
		if isList {
			return pythonError // list has no .keys()
		}
		for _, field := range []string{"check_type", "overridden_by_policy", "created_by", "created_time", "modified_by", "modified_time"} {
			delete(input, field)
		}
		if before["check_type"] == "eventlog" {
			if raw, ok := input["event_id_is_wildcard"]; ok && rawTruthy(raw) {
				input["event_id"] = json.RawMessage("0")
			}
		}
		values, problems, err := validateSerializer(tx, input, checkParsers(), checkRelations)
		if err != nil {
			return err
		}
		if len(problems) > 0 {
			return problems
		}
		after := map[string]any{}
		for k, v := range before {
			after[k] = v
		}
		for k, v := range values {
			after[k] = v
		}
		if err := validateHardwareCheck(after); err != nil {
			return err
		}
		if err := resetHardwareEvidence(tx, id, before, after); err != nil {
			return err
		}
		// Safer than Django: an edit cannot move a check to an agent outside scope.
		if !jsonEqual(before["agent"], after["agent"]) {
			if err := s.hasPermOnAgentPK(tx, c, after["agent"]); err != nil {
				return err
			}
		}
		if err := s.clearCheckCache(c, tx, after); err != nil {
			return err
		}
		var label string
		if desc, label, err = checkLabels(tx, after); err != nil {
			return err
		}
		if !jsonEqual(before, after) {
			if err := coreAudit(tx, c, "GetUpdateDeleteCheck", "modify", "check", label, &id, before, after, nil); err != nil {
				return err
			}
		}
		stampAudit(after, principal(c).User.Username, time.Now().UTC(), false)
		payload, err := checkPayload(after)
		if err != nil {
			return err
		}
		columns := checkDBColumns("modified_time")
		sets := make([]string, len(columns))
		for i, column := range columns {
			sets[i] = column + " = data." + column
		}
		if err := tx.Exec("UPDATE checks_check SET "+strings.Join(sets, ",")+" FROM jsonb_populate_record(NULL::checks_check, ?::jsonb) data WHERE checks_check.id = ?", payload, id).Error; err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return coreError(c, err)
	}
	return c.JSON(desc + " was edited!")
}

func (s *Server) deleteCheck(c fiber.Ctx) error {
	id, err := identifier(c)
	if err != nil {
		return err
	}
	var desc string
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		before, err := readCheckForWrite(tx, id)
		if err != nil {
			return err
		}
		if err := s.hasPermOnAgentPK(tx, c, before["agent"]); err != nil {
			return err
		}
		var label string
		if desc, label, err = checkLabels(tx, before); err != nil {
			return err
		}
		if err := s.clearCheckCache(c, tx, before); err != nil {
			return err
		}
		// Django's collector: alerts and results cascade, tasks lose the check
		// through a bulk UPDATE (no task save hook, audit or resync).
		var alerts []int64
		if err := tx.Raw("SELECT id FROM alerts_alert WHERE assigned_check_id = ? ORDER BY id FOR UPDATE", id).Scan(&alerts).Error; err != nil {
			return err
		}
		if _, err := database.DeleteAlerts(tx, alerts); err != nil {
			return err
		}
		for _, query := range []string{
			"DELETE FROM checks_checkresult WHERE assigned_check_id = ?",
			"UPDATE autotasks_automatedtask SET assigned_check_id = NULL WHERE assigned_check_id = ?",
			"DELETE FROM checks_check WHERE id = ?",
		} {
			if err := tx.Exec(query, id).Error; err != nil {
				return err
			}
		}
		before["id"] = nil
		return coreAudit(tx, c, "GetUpdateDeleteCheck", "delete", "check", label, &id, before, nil, nil)
	})
	if err != nil {
		return coreError(c, err)
	}
	return c.JSON(desc + " was deleted!")
}
