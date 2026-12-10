package httpapi

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/Janqu/qdt-rmm-go/internal/mesh"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

// Copies of settings.LINUX_AGENT_SCRIPT and settings.MAC_UNINSTALL, which
// Django sends as the uninstall "code"; a test keeps them byte-identical.
//
//go:embed payloads/agent_linux.sh
var linuxAgentScript string

//go:embed payloads/mac_uninstall.sh
var macUninstallScript string

// registerAgentWrites covers GetUpdateDeleteAgent PUT/DELETE and the
// GetAddNotes POST that agents/urls.py also routes under <agent_id>/notes/.
func (s *Server) registerAgentWrites(app *fiber.App) {
	app.Put("/agents/:agent_id/", s.authenticate, s.editAgent)
	app.Delete("/agents/:agent_id/", s.authenticate, s.uninstallAgent)
	app.Post("/agents/:agent_id/notes/", s.authenticate, s.agentScopedNotePost)
}

// agentScopedNotePost: Django dispatches this URL to GetAddNotes.post(self,
// request), which takes no agent_id. Once AgentNotesPerms passes, the call
// raises TypeError (HTTP 500) before anything is written. Notes are added
// through POST /agents/notes/.
func (s *Server) agentScopedNotePost(c fiber.Ctx) error {
	if _, err := agentID(c); err != nil {
		return err
	}
	if err := notesPerm(c); err != nil {
		return err
	}
	return errors.New("GetAddNotes.post() got an unexpected keyword argument 'agent_id'")
}

// agentAuditValue is AgentAuditSerializer: every column except disks,
// services and wmi_detail, relations by pk and DRF-formatted datetimes.
func agentAuditValue(tx *gorm.DB, pk int64) (map[string]any, error) {
	row, err := readRow(tx, "agents_agent", pk, false)
	if err != nil {
		return nil, lookupError(err, "Agent")
	}
	for _, field := range []string{"disks", "services", "wmi_detail"} {
		delete(row, field)
	}
	renameAlertFields(row, "site", "policy", "alert_template")
	for _, field := range []string{"last_seen", "patches_last_installed"} {
		if text, ok := row[field].(string); ok {
			parsed, err := time.Parse(time.RFC3339Nano, text)
			if err != nil {
				return nil, err
			}
			row[field] = *datetime(&parsed)
		}
	}
	channels := []int64{}
	if err := tx.Table("agents_agent_matrix_channels").Where("agent_id = ?", pk).Order("matrixchannel_id").Pluck("matrixchannel_id", &channels).Error; err != nil {
		return nil, err
	}
	row["matrix_channels"] = channels
	return row, nil
}

func writeAgentAudit(tx *gorm.DB, c fiber.Ctx, id, action string, before, after map[string]any) error {
	actor := principal(c).User.Username
	hostname, _ := before["hostname"].(string)
	agentID, _ := before["agent_id"].(string)
	verb := map[string]string{"modify": "modified", "delete": "deleted"}[action]
	entry := audit.Entry{Username: actor, Agent: &hostname, AgentID: &agentID, Action: action, ObjectType: "agent",
		Message: actor + " " + verb + " agent " + hostname, BeforeValue: before,
		DebugInfo: debugInfo(c, "GetUpdateDeleteAgent", map[string]any{"agent_id": id})}
	if action == "delete" && c.Query("force") == "true" {
		entry.DebugInfo["forced_offline_delete"] = true
	}
	if after != nil {
		entry.AfterValue = after
	}
	return audit.Write(tx, entry)
}

func copyMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// timeZoneSpec is ChoiceField(TZ_CHOICES, allow_null=True, allow_blank=True).
func timeZoneSpec(raw json.RawMessage) (any, any) {
	if jsonType(raw) == "NoneType" {
		return nil, nil
	}
	var text string
	if jsonType(raw) == "str" && json.Unmarshal(raw, &text) == nil && text == "" {
		return "", nil
	}
	return choiceSpec(allTimezones...)(raw)
}

// validateAgentEdit is GetUpdateDeleteAgent.InputSerializer(partial=True).
// Values are keyed by serializer field; relations hold a pk or nil.
func validateAgentEdit(tx *gorm.DB, input map[string]json.RawMessage, current map[string]any) (map[string]any, []int64, bool, error) {
	parsers := map[string]parser{
		"monitoring_type": choiceSpec("server", "workstation"),
		"description":     charSpec(255, true, true),
		"offline_time":    posIntSpec, "overdue_time": posIntSpec, "check_interval": posIntSpec,
		"time_zone":            timeZoneSpec,
		"default_shell":        choiceSpec("use_global", "cmd", "powershell", "bash", "custom"),
		"default_shell_custom": charSpec(512, false, true),
	}
	for _, field := range []string{"maintenance_mode", "block_policy_inheritance", "overdue_email_alert", "overdue_text_alert", "overdue_dashboard_alert", "portal_power_locked"} {
		parsers[field] = boolSpec
	}
	values, err := parseFields(input, parsers)
	problems := nestedValidation{}
	if err != nil {
		if !errors.As(err, &problems) {
			return nil, nil, false, err
		}
		values = map[string]any{}
	}
	for field, table := range map[string]string{"site": "clients_site", "policy": "automation_policy"} {
		raw, ok := input[field]
		if !ok {
			continue
		}
		var text string
		if jsonType(raw) == "str" && json.Unmarshal(raw, &text) == nil && text == "" {
			raw = json.RawMessage("null") // RelatedField.run_validation
		}
		if field == "site" && jsonType(raw) == "NoneType" {
			problems[field] = []string{"This field may not be null."}
			continue
		}
		pk, messages, err := nullableRelation(tx, raw, table)
		if err != nil {
			return nil, nil, false, err
		}
		switch {
		case len(messages) > 0:
			problems[field] = messages
		case pk == nil:
			values[field] = nil
		default:
			values[field] = *pk
		}
	}
	if raw, ok := input["tags"]; ok {
		tags, err := agentTags(raw)
		if err != nil {
			problems["tags"] = []string{err.Error()}
		} else {
			values["tags"] = tags
		}
	}
	_, channelsSet := input["matrix_channels"]
	channels, messages, err := roleRelation(tx, input, "matrix_channels", "alerts_matrixchannel")
	if err != nil {
		return nil, nil, false, err
	}
	if len(messages) > 0 {
		problems["matrix_channels"] = messages
	}
	if len(problems) > 0 {
		return nil, nil, false, problems
	}

	// InputSerializer.validate: normalise and check the shell for the platform.
	shell, _ := current["default_shell"].(string)
	if v, ok := values["default_shell"].(string); ok {
		shell = v
	}
	custom, _ := current["default_shell_custom"].(string)
	if v, ok := values["default_shell_custom"].(string); ok {
		custom = v
	}
	shell, custom = strings.ToLower(strings.TrimSpace(shell)), strings.TrimSpace(custom)
	if shell == "" || shell == "none" || shell == "null" {
		shell = "use_global"
	}
	allowed, message := []string{"use_global"}, "Invalid default shell for this agent OS."
	switch current["plat"] {
	case "windows":
		allowed, message = []string{"use_global", "cmd", "powershell", "custom"}, "Invalid default shell for Windows agent. Use global default, 'cmd', 'powershell' or 'custom'."
	case "linux":
		allowed, message = []string{"use_global", "bash", "custom"}, "Invalid default shell for Linux agent. Use global default, 'bash' or 'custom'."
	case "darwin":
		allowed, message = []string{"use_global", "bash", "custom"}, "Invalid default shell for macOS agent. Use global default, 'bash' or 'custom'."
	}
	ok := false
	for _, choice := range allowed {
		ok = ok || choice == shell
	}
	if !ok {
		return nil, nil, false, nestedValidation{"default_shell": []string{message}}
	}
	if shell == "custom" && custom == "" {
		return nil, nil, false, nestedValidation{"default_shell_custom": []string{"Custom shell path must be provided."}}
	}
	values["default_shell"] = shell
	return values, channels, channelsSet, nil
}

// agentTags normalises a tag list: trimmed, case-insensitively unique, at
// most 30 tags of 1..40 characters. Order is kept for display.
func agentTags(raw json.RawMessage) ([]string, error) {
	list, err := bulkStringList(raw, "tags", true)
	if err != nil {
		return nil, errors.New("A list of strings is required.")
	}
	out, seen := []string{}, map[string]bool{}
	for _, tag := range list {
		tag = strings.TrimSpace(tag)
		if tag == "" || seen[strings.ToLower(tag)] {
			continue
		}
		if strings.ContainsRune(tag, 0) {
			return nil, errors.New("A tag may not contain NUL characters.")
		}
		if utf8.RuneCountInString(tag) > 40 {
			return nil, errors.New("A tag may have at most 40 characters.")
		}
		seen[strings.ToLower(tag)] = true
		out = append(out, tag)
	}
	if len(out) > 30 {
		return nil, errors.New("At most 30 tags are allowed.")
	}
	return out, nil
}

// agentPolicyEdit is the WinUpdatePolicySerializer step of the agent edit.
type agentPolicyEdit struct {
	id            int64
	before, after map[string]any
}

// validateAgentPolicyEdit mirrors agent.winupdatepolicy.get() and
// WinUpdatePolicySerializer(instance, data=request.data["winupdatepolicy"][0]).
// Every policy field has a default, so the full update validates like a partial one.
func (s *Server) validateAgentPolicyEdit(tx *gorm.DB, c fiber.Ctx, agentPK int64, raw json.RawMessage) (*agentPolicyEdit, error) {
	var ids []int64
	if err := tx.Table("winupdate_winupdatepolicy").Where("agent_id = ?", agentPK).Order("id").Limit(2).Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	if len(ids) != 1 {
		return nil, errors.New("agent.winupdatepolicy.get() did not return exactly one policy") // Django: 500
	}
	var item json.RawMessage
	var items []json.RawMessage
	var text string
	switch {
	case jsonType(raw) == "list" && json.Unmarshal(raw, &items) == nil && len(items) > 0:
		item = items[0]
	case jsonType(raw) == "str" && json.Unmarshal(raw, &text) == nil && text != "":
		item = json.RawMessage(`"x"`) // a string's first character
	default:
		return nil, errors.New("request.data[\"winupdatepolicy\"][0] failed") // Django: 500
	}
	if jsonType(item) == "NoneType" {
		return nil, nestedValidation{"non_field_errors": []string{"No data provided"}}
	}
	var input map[string]json.RawMessage
	if jsonType(item) != "dict" || json.Unmarshal(item, &input) != nil {
		return nil, nestedValidation{"non_field_errors": []string{"Invalid data. Expected a dictionary, but got " + jsonType(item) + "."}}
	}
	before, err := readRow(tx, "winupdate_winupdatepolicy", ids[0], true)
	if err != nil {
		return nil, err
	}
	values, err := parseFields(input, patchPolicyParsers())
	problems := nestedValidation{}
	if err != nil {
		if !errors.As(err, &problems) {
			return nil, err
		}
		values = map[string]any{}
	}
	for field, table := range map[string]string{"agent": "agents_agent", "policy": "automation_policy"} {
		if raw, ok := input[field]; ok {
			var text string
			if jsonType(raw) == "str" && json.Unmarshal(raw, &text) == nil && text == "" {
				raw = json.RawMessage("null")
			}
			pk, messages, err := nullableRelation(tx, raw, table)
			if err != nil {
				return nil, err
			}
			if len(messages) > 0 {
				problems[field] = messages
			} else if pk == nil {
				values[field+"_id"] = nil
			} else {
				values[field+"_id"] = *pk
			}
		}
	}
	if len(problems) > 0 {
		return nil, problems
	}
	after := copyMap(before)
	for key, value := range values {
		after[key] = value
	}
	// Django does not authorize a reassigned policy; Go checks the new agent.
	if !jsonEqual(after["agent_id"], before["agent_id"]) {
		if err := s.hasPermOnAgentPK(tx, c, after["agent_id"]); err != nil {
			return nil, err
		}
	}
	return &agentPolicyEdit{id: ids[0], before: before, after: after}, nil
}

func (s *Server) saveAgentPolicyEdit(tx *gorm.DB, c fiber.Ctx, id string, edit *agentPolicyEdit) error {
	var name string
	table, column, value := "automation_policy", "name", edit.after["policy_id"]
	if edit.after["agent_id"] != nil {
		table, column, value = "agents_agent", "hostname", edit.after["agent_id"]
	}
	if value == nil {
		return errors.New("WinUpdatePolicy.__str__ without agent or policy") // Django: AttributeError
	}
	if err := tx.Table(table).Select(column).Where("id = ?", value).Scan(&name).Error; err != nil {
		return err
	}
	old, current := patchPolicyProjection(edit.before), patchPolicyProjection(edit.after)
	actor := principal(c).User.Username
	if !jsonEqual(old, current) {
		if err := audit.Write(tx, audit.Entry{Username: actor, Action: "modify", ObjectType: "winupdatepolicy",
			BeforeValue: old, AfterValue: current, Message: actor + " modified winupdatepolicy " + name,
			DebugInfo: debugInfo(c, "GetUpdateDeleteAgent", map[string]any{"agent_id": id})}); err != nil {
			return err
		}
	}
	after := edit.after
	if text, _ := after["created_by"].(string); text == "" {
		after["created_by"] = actor
	}
	after["modified_by"], after["modified_time"] = actor, time.Now().UTC()
	payload, err := json.Marshal(after)
	if err != nil {
		return err
	}
	sets := []string{}
	for _, column := range []string{"created_by", "modified_by", "modified_time", "agent_id", "policy_id", "critical", "important", "moderate", "low", "other", "run_time_hour", "run_time_frequency", "run_time_days", "run_time_day", "reboot_after_install", "reprocess_failed_inherit", "reprocess_failed", "reprocess_failed_times", "email_if_fail"} {
		sets = append(sets, column+" = data."+column)
	}
	return tx.Exec("UPDATE winupdate_winupdatepolicy SET "+strings.Join(sets, ",")+" FROM jsonb_populate_record(NULL::winupdate_winupdatepolicy, ?::jsonb) data WHERE winupdate_winupdatepolicy.id = ?", string(payload), edit.id).Error
}

// saveAgentCustomValues is the AgentCustomFieldSerializer loop of the edit view.
func saveAgentCustomValues(tx *gorm.DB, agentPK int64, values []customValue) error {
	for _, v := range values {
		var ids []int64
		if err := tx.Raw("SELECT id FROM agents_agentcustomfield WHERE field_id = ? AND agent_id = ? FOR UPDATE", v.field, agentPK).Scan(&ids).Error; err != nil {
			return err
		}
		if len(ids) > 1 {
			return errors.New("multiple custom field values for one field") // Django: MultipleObjectsReturned
		}
		if !v.multiSet && len(ids) == 0 {
			empty := "[]"
			v.multiple = &empty
		}
		arr, arrArgs := pgArray(v.multiple)
		if len(ids) == 0 {
			args := append([]any{v.field, agentPK, v.str, v.boolean}, arrArgs...)
			if err := tx.Exec("INSERT INTO agents_agentcustomfield (field_id, agent_id, string_value, bool_value, multiple_value) VALUES (?, ?, ?, ?, "+arr+")", args...).Error; err != nil {
				return err
			}
			continue
		}
		var sets []string
		var args []any
		if v.strSet {
			sets, args = append(sets, "string_value = ?"), append(args, v.str)
		}
		if v.boolSet {
			sets, args = append(sets, "bool_value = ?"), append(args, v.boolean)
		}
		if v.multiSet {
			sets, args = append(sets, "multiple_value = "+arr), append(args, arrArgs...)
		}
		if len(sets) > 0 {
			if err := tx.Exec("UPDATE agents_agentcustomfield SET "+strings.Join(sets, ", ")+" WHERE id = ?", append(args, ids[0])...).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

// siteInRoleScope is _has_perm_on_site for an existing site.
func siteInRoleScope(tx *gorm.DB, c fiber.Ctx, site int64) (bool, error) {
	p := principal(c)
	if p.User.IsSuperuser || (p.Role != nil && p.Role.IsSuperuser) {
		return true, nil
	}
	if p.Role == nil {
		return false, nil
	}
	var allowed bool
	err := tx.Raw(`SELECT EXISTS(SELECT 1 FROM clients_site s WHERE s.id = ? AND (
 (NOT EXISTS (SELECT 1 FROM accounts_role_can_view_clients WHERE role_id = ?) AND NOT EXISTS (SELECT 1 FROM accounts_role_can_view_sites WHERE role_id = ?))
 OR s.client_id IN (SELECT client_id FROM accounts_role_can_view_clients WHERE role_id = ?)
 OR s.id IN (SELECT site_id FROM accounts_role_can_view_sites WHERE role_id = ?)))`, site, p.Role.ID, p.Role.ID, p.Role.ID, p.Role.ID).Scan(&allowed).Error
	return allowed, err
}

// editAgent is GetUpdateDeleteAgent.put. Django saves the agent, the patch
// policy and each custom field separately without a transaction, so a later
// validation error leaves earlier saves behind; here everything is validated
// first and committed atomically with its audit entries.
func (s *Server) editAgent(c fiber.Ctx) error {
	id, err := agentID(c)
	if err != nil {
		return err
	}
	if !principal(c).Can("can_edit_agent") {
		return errForbidden()
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return err
	}
	reevaluated := false
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var pk int64
		if err := tx.Raw("SELECT id FROM agents_agent WHERE agent_id = ? FOR UPDATE", id).Scan(&pk).Error; err != nil {
			return err
		}
		if pk == 0 {
			return agentNotFound()
		}
		input, err := jsonObject(c)
		if err != nil {
			return err
		}
		before, err := agentAuditValue(tx, pk)
		if err != nil {
			return err
		}
		values, channels, channelsSet, err := validateAgentEdit(tx, input, before)
		if err != nil {
			return err
		}
		if site, ok := values["site"].(int64); ok && !jsonEqual(site, before["site"]) {
			// Django does not authorize the destination site; Go requires it in scope.
			allowed, err := siteInRoleScope(tx, c, site)
			if err != nil {
				return err
			}
			if !allowed {
				return errForbidden()
			}
		}
		var policy *agentPolicyEdit
		if raw, ok := input["winupdatepolicy"]; ok {
			if policy, err = s.validateAgentPolicyEdit(tx, c, pk, raw); err != nil {
				return err
			}
		}
		customs, err := parseCustomValues(tx, input)
		if err != nil {
			return err
		}

		after := copyMap(before)
		for key, value := range values {
			after[key] = value
		}
		columns := map[string]any{}
		for key, value := range values {
			if key == "site" || key == "policy" {
				key += "_id"
			}
			if tags, ok := value.([]string); ok {
				raw, _ := json.Marshal(tags)
				value = gorm.Expr("ARRAY(SELECT jsonb_array_elements_text(?::jsonb))", string(raw))
			}
			columns[key] = value
		}
		if len(columns) > 0 {
			if err := tx.Table("agents_agent").Where("id = ?", pk).Updates(columns).Error; err != nil {
				return err
			}
		}
		actor := principal(c).User.Username
		final := map[string]any{"modified_by": actor, "modified_time": time.Now().UTC()}
		if text, _ := before["created_by"].(string); text == "" {
			final["created_by"] = actor
		}
		for _, field := range []string{"monitoring_type", "site", "policy", "block_policy_inheritance"} {
			reevaluated = reevaluated || !jsonEqual(before[field], after[field])
		}
		if reevaluated {
			// Agent.save runs set_alert_template, whose own save audits first
			// (before modified_by is assigned); the outer save audits again.
			row, err := readRow(tx, "agents_agent", pk, false)
			if err != nil {
				return err
			}
			template, err := effectiveCheckAlertTemplate(tx, row)
			if err != nil {
				return err
			}
			var templateID any
			if template != nil {
				templateID = template["id"]
			}
			after["alert_template"], final["alert_template_id"] = templateID, templateID
			if err := writeAgentAudit(tx, c, id, "modify", before, after); err != nil {
				return err
			}
			saved := copyMap(before)
			saved["alert_template"] = templateID
			after = copyMap(after)
			after["modified_by"] = actor
			if final["created_by"] != nil {
				after["created_by"] = actor
			}
			before = saved
		}
		if !jsonEqual(before, after) {
			if err := writeAgentAudit(tx, c, id, "modify", before, after); err != nil {
				return err
			}
		}
		if err := tx.Table("agents_agent").Where("id = ?", pk).Updates(final).Error; err != nil {
			return err
		}
		if channelsSet {
			if err := tx.Exec("DELETE FROM agents_agent_matrix_channels WHERE agent_id = ? AND NOT (matrixchannel_id = ANY(?::int[]))", pk, int64Array(channels)).Error; err != nil {
				return err
			}
			for _, channel := range channels {
				if err := tx.Exec("INSERT INTO agents_agent_matrix_channels (agent_id, matrixchannel_id) SELECT ?, ? WHERE NOT EXISTS (SELECT 1 FROM agents_agent_matrix_channels WHERE agent_id = ? AND matrixchannel_id = ?)", pk, channel, pk, channel).Error; err != nil {
					return err
				}
			}
		}
		if policy != nil {
			if err := s.saveAgentPolicyEdit(tx, c, id, policy); err != nil {
				return err
			}
		}
		if err := saveAgentCustomValues(tx, pk, customs); err != nil {
			return err
		}
		return mesh.Enqueue(tx) // sync_mesh_perms_task.delay()
	})
	if err != nil {
		return coreError(c, err)
	}
	// Django leaves agent-keyed policy check/task caches to expire (600s);
	// clearing them only makes Python recompute with the new site/policy.
	if reevaluated && s.Cache != nil {
		_ = s.Cache.Del(c.Context(), ":1:agent_"+id+"_checks", ":1:agent_"+id+"_tasks").Err()
	}
	return c.JSON("The agent was updated successfully")
}

func int64Array(ids []int64) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = fmt.Sprint(id)
	}
	return "{" + strings.Join(parts, ",") + "}"
}

// agentDeleteStatements are Django's Collector cascade for Agent (generated
// from the model graph): CASCADE deletes, SET_NULL updates and M2M rows. The
// PostgreSQL foreign keys implement none of this; cascaded instances are not
// audited. qdt_snmp_snmpdevice.probe_agent_id is PROTECT and stays checked.
var agentDeleteStatements = []string{
	`DELETE FROM agents_agent_matrix_channels WHERE agent_id = @a`,
	`DELETE FROM accounts_user_groups WHERE user_id IN (SELECT id FROM accounts_user WHERE agent_id = @a)`,
	`DELETE FROM accounts_user_user_permissions WHERE user_id IN (SELECT id FROM accounts_user WHERE agent_id = @a)`,
	`DELETE FROM authtoken_token WHERE user_id IN (SELECT id FROM accounts_user WHERE agent_id = @a)`,
	`DELETE FROM clients_deployment WHERE auth_token_id IN (SELECT digest FROM knox_authtoken WHERE user_id IN (SELECT id FROM accounts_user WHERE agent_id = @a))`,
	`DELETE FROM knox_authtoken WHERE user_id IN (SELECT id FROM accounts_user WHERE agent_id = @a)`,
	`DELETE FROM accounts_apikey WHERE user_id IN (SELECT id FROM accounts_user WHERE agent_id = @a)`,
	`DELETE FROM account_emailconfirmation WHERE email_address_id IN (SELECT id FROM account_emailaddress WHERE user_id IN (SELECT id FROM accounts_user WHERE agent_id = @a))`,
	`DELETE FROM account_emailaddress WHERE user_id IN (SELECT id FROM accounts_user WHERE agent_id = @a)`,
	`DELETE FROM socialaccount_socialtoken WHERE account_id IN (SELECT id FROM socialaccount_socialaccount WHERE user_id IN (SELECT id FROM accounts_user WHERE agent_id = @a))`,
	`DELETE FROM socialaccount_socialaccount WHERE user_id IN (SELECT id FROM accounts_user WHERE agent_id = @a)`,
	`UPDATE agents_note SET user_id = NULL WHERE user_id IN (SELECT id FROM accounts_user WHERE agent_id = @a)`,
	`DELETE FROM agents_pushtoken WHERE user_id IN (SELECT id FROM accounts_user WHERE agent_id = @a)`,
	`DELETE FROM qdt_reports_reportconfiguration WHERE owner_id IN (SELECT id FROM accounts_user WHERE agent_id = @a)`,
	`DELETE FROM qdt_reports_reportrun WHERE owner_id IN (SELECT id FROM accounts_user WHERE agent_id = @a)`,
	`DELETE FROM qdt_reports_reportdelivery_matrix_channels WHERE reportdelivery_id IN (SELECT id FROM qdt_reports_reportdelivery WHERE owner_id IN (SELECT id FROM accounts_user WHERE agent_id = @a))`,
	`DELETE FROM qdt_reports_reportdelivery WHERE owner_id IN (SELECT id FROM accounts_user WHERE agent_id = @a)`,
	`UPDATE qdt_inventory_assetevent SET actor_id = NULL WHERE actor_id IN (SELECT id FROM accounts_user WHERE agent_id = @a)`,
	`UPDATE qdt_inventory_assetattachment SET uploaded_by_id = NULL WHERE uploaded_by_id IN (SELECT id FROM accounts_user WHERE agent_id = @a)`,
	`DELETE FROM core_aichatmessage WHERE session_id IN (SELECT id FROM core_aichatsession WHERE user_id IN (SELECT id FROM accounts_user WHERE agent_id = @a))`,
	`DELETE FROM core_aichatsession WHERE user_id IN (SELECT id FROM accounts_user WHERE agent_id = @a)`,
	`DELETE FROM accounts_user WHERE agent_id = @a`,
	`DELETE FROM agents_note WHERE agent_id = @a`,
	`DELETE FROM agents_agentcustomfield WHERE agent_id = @a`,
	`DELETE FROM agents_agenthistory WHERE agent_id = @a`,
	`DELETE FROM checks_checkresult WHERE assigned_check_id IN (SELECT id FROM checks_check WHERE agent_id = @a)`,
	`UPDATE autotasks_automatedtask SET assigned_check_id = NULL WHERE assigned_check_id IN (SELECT id FROM checks_check WHERE agent_id = @a)`,
	`DELETE FROM alerts_matrixdelivery WHERE alert_id IN (SELECT id FROM alerts_alert WHERE assigned_check_id IN (SELECT id FROM checks_check WHERE agent_id = @a))`,
	`DELETE FROM alerts_alert WHERE assigned_check_id IN (SELECT id FROM checks_check WHERE agent_id = @a)`,
	`DELETE FROM checks_check WHERE agent_id = @a`,
	`DELETE FROM checks_checkresult WHERE agent_id = @a`,
	`DELETE FROM winupdate_winupdate WHERE agent_id = @a`,
	`DELETE FROM winupdate_winupdatepolicy WHERE agent_id = @a`,
	`UPDATE qdt_inventory_asset SET agent_id = NULL WHERE agent_id = @a`,
	`DELETE FROM software_installedsoftware WHERE agent_id = @a`,
	`DELETE FROM automation_policy_excluded_agents WHERE agent_id = @a`,
	`DELETE FROM autotasks_taskresult WHERE task_id IN (SELECT id FROM autotasks_automatedtask WHERE agent_id = @a)`,
	`DELETE FROM alerts_matrixdelivery WHERE alert_id IN (SELECT id FROM alerts_alert WHERE assigned_task_id IN (SELECT id FROM autotasks_automatedtask WHERE agent_id = @a))`,
	`DELETE FROM alerts_alert WHERE assigned_task_id IN (SELECT id FROM autotasks_automatedtask WHERE agent_id = @a)`,
	`DELETE FROM autotasks_automatedtask WHERE agent_id = @a`,
	`DELETE FROM autotasks_taskresult WHERE agent_id = @a`,
	`DELETE FROM logs_debuglog WHERE agent_id = @a`,
	`DELETE FROM logs_pendingaction WHERE agent_id = @a`,
	`DELETE FROM alerts_matrixdelivery WHERE alert_id IN (SELECT id FROM alerts_alert WHERE agent_id = @a)`,
	`DELETE FROM alerts_alert WHERE agent_id = @a`,
	`DELETE FROM alerts_alerttemplate_excluded_agents WHERE agent_id = @a`,
	`DELETE FROM agents_agent WHERE id = @a`,
}

// Older installations do not have the optional mobile push-token table.
// Check before executing SQL: a missing relation would abort the transaction.
func deleteAgentRelations(tx *gorm.DB, pk int64) error {
	var pushTokensAvailable bool
	if err := tx.Raw("SELECT to_regclass('agents_pushtoken') IS NOT NULL").Scan(&pushTokensAvailable).Error; err != nil {
		return err
	}
	for _, statement := range agentDeleteStatements {
		if !pushTokensAvailable && statement == `DELETE FROM agents_pushtoken WHERE user_id IN (SELECT id FROM accounts_user WHERE agent_id = @a)` {
			continue
		}
		if err := tx.Exec(statement, map[string]any{"a": pk}).Error; err != nil {
			return err
		}
	}
	return nil
}

func agentUninstallCode(plat string) string {
	switch plat {
	case "linux":
		return linuxAgentScript
	case "darwin":
		return macUninstallScript
	}
	return "foo" // Django's Windows stub
}

// debugLogError is DebugLog.error(message, log_type=AGENT_ISSUES) without an agent.
func debugLogError(db *gorm.DB, message string) error {
	return db.Exec(`INSERT INTO logs_debuglog (entry_time,agent_id,log_level,log_type,message) SELECT ?,NULL,'error','agent_issues',?
 WHERE (SELECT agent_debug_level FROM core_coresettings ORDER BY id LIMIT 1) IN ('info','warning','error')`, time.Now().UTC(), message).Error
}

// uninstallAgent is GetUpdateDeleteAgent.delete. Native removal requires an
// agent acknowledgement unless the operator explicitly forces a DB-only
// deletion. The uninstall request is never retried after an ambiguous result.
func (s *Server) uninstallAgent(c fiber.Ctx) error {
	force := c.Query("force") == "true"
	if raw := c.Query("force"); raw != "" && raw != "true" && raw != "false" {
		return fiber.NewError(400, "force must be true or false.")
	}
	if s.AgentRemovalsEnabled && !force {
		return s.queueAgentRemoval(c)
	}
	id, err := agentID(c)
	if err != nil {
		return err
	}
	if !principal(c).Can("can_uninstall_agents") {
		return errForbidden()
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return err
	}
	if s.NATS == nil && !force {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	var hostname string
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		var pk int64
		if err := tx.Raw("SELECT id FROM agents_agent WHERE agent_id = ? FOR UPDATE", id).Scan(&pk).Error; err != nil {
			return err
		}
		if pk == 0 {
			return agentNotFound()
		}
		before, err := agentAuditValue(tx, pk)
		if err != nil {
			return err
		}
		hostname, _ = before["hostname"].(string)
		plat, _ := before["plat"].(string)
		if err := agentRemovalAllowed(tx, pk); err != nil {
			return err
		}
		if !force {
			reply, err := s.NATS.Request(c.Context(), id, map[string]any{"func": "uninstall", "code": agentUninstallCode(plat)}, 10*time.Second)
			if err != nil || !agentUninstallAcknowledged(reply) {
				return fiber.NewError(409, "Agent did not acknowledge uninstall. Retry only after verifying the agent state, or use force=true for an explicit offline deletion.")
			}
		}
		if err := deleteAgentRelations(tx, pk); err != nil {
			return err
		}
		if err := tx.Exec("SET CONSTRAINTS ALL IMMEDIATE").Error; err != nil {
			return err
		}
		// Django audits the deleted instance: pk cleared, so DRF lists no M2M.
		before["id"], before["matrix_channels"] = nil, []int64{}
		if err := writeAgentAudit(tx, c, id, "delete", before, nil); err != nil {
			return err
		}
		return nil
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23503" {
		return c.Status(409).JSON(fiber.Map{"detail": "The agent is still referenced (for example as an SNMP probe or backup replica) and cannot be removed."})
	}
	if err != nil {
		return err
	}
	s.reloadNATSAuth(c.Context())
	if force {
		return c.JSON(hostname + " was forcibly removed without contacting the agent.")
	}
	return c.JSON(hostname + " will now be uninstalled.")
}

// reloadNATSAuth is reload_nats(): it regenerates the NATS authorization
// include from the committed agents (atomic replace; the broker reloads it on
// change) so removed agent credentials stop authenticating. Without
// NATS_AUTH_CONFIG the include is not managed here. Failures are logged; the
// periodic synchronization retries every two seconds.
func (s *Server) reloadNATSAuth(ctx context.Context) {
	if s.NATSAuth == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	if s.NATSAuth.Reload(ctx) == nil {
		return
	}
	s.Logger.Error("NATS credential reload failed")
	if err := debugLogError(s.DB.WithContext(ctx), "Unable to reload the NATS authorization configuration; removed agent credentials remain valid until the next successful synchronization."); err != nil {
		s.Logger.Error("debug log write failed", "error_type", fmt.Sprintf("%T", err))
	}
}
